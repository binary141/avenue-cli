package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/binary141/avenue/sdk"
)

// downloadFileMode is the permission for a downloaded file. Downloads are the
// user's own data, so only the owner can read them.
const downloadFileMode = 0o600

// maxRenameSuffix is the highest " (n)" number tried for a download that would
// overwrite an existing file. It bounds the search, so a folder full of copies
// can't make a download loop forever.
const maxRenameSuffix = 999

// onExisting says what a download does when its destination already exists.
type onExisting int

const (
	// renameOnExisting saves under a numbered name such as "scan (1).pdf". It is
	// the default.
	renameOnExisting onExisting = iota
	// refuseOnExisting fails and leaves the existing file alone (--no-rename).
	refuseOnExisting
	// replaceOnExisting overwrites the existing file (--force).
	replaceOnExisting
)

func newDownloadCmd() *cobra.Command {
	var output string
	var force, noRename bool

	cmd := &cobra.Command{
		Use:   "download [path]",
		Short: "Download one file, by its path such as Photos/2026/scan.pdf, or browse for it",
		Long: `Download one file from the signed-in account. The path is slash-separated folder
names from the root, ending with the file name. Without a path, a terminal shows
a file browser: enter a number to open a folder or download a file, ".." to go
up, and "q" to cancel. The file is saved in the current directory under its own
name unless --output is given.

If the local file already exists, the download is saved under a numbered name,
such as "scan (1).pdf", the way file managers name copies. Use --no-rename to
fail instead, or --force to replace the existing file. The download is written to
a hidden ".name.part" file and moved into place only once it has the recorded
size and checksum, so an interrupted download never looks finished. Ctrl+C
removes the partial file.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// --force takes precedence over --no-rename when both are given.
			policy := renameOnExisting
			if noRename {
				policy = refuseOnExisting
			}
			if force {
				policy = replaceOnExisting
			}
			if len(args) == 0 {
				return runDownloadBrowse(cmd, output, policy)
			}
			return runDownload(cmd, args[0], output, policy)
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "local path to write the file to (default: the file's name in the current directory)")
	cmd.Flags().BoolVar(&force, "force", false, "replace the local file if it already exists")
	cmd.Flags().BoolVar(&noRename, "no-rename", false, "fail if the local file already exists, instead of saving under a numbered name")
	return cmd
}

func runDownload(cmd *cobra.Command, remotePath, output string, policy onExisting) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	c := sdk.NewClient(cfg.Server)
	h := authHeader(cfg.SessionID)

	file, err := findFile(c, h, remotePath)
	if isUnauthorized(err) {
		return errSessionExpired
	}
	if err != nil {
		return err
	}
	return saveFile(cmd, c, h, file, output, policy, cfg.DownloadDir)
}

// runDownloadBrowse lets the user pick the file to download from a browser.
func runDownloadBrowse(cmd *cobra.Command, output string, policy onExisting) error {
	if terminalFile(cmd.InOrStdin()) == nil {
		return errors.New("give the path of a file to download, such as Photos/2026/scan.pdf; the browser needs a terminal")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	c := sdk.NewClient(cfg.Server)
	h := authHeader(cfg.SessionID)

	item, err := browseDownload(c, h, newPrompter(cmd.InOrStdin(), cmd.ErrOrStderr()))
	if isUnauthorized(err) {
		return errSessionExpired
	}
	if err != nil {
		return err
	}
	return saveFile(cmd, c, h, sdk.File{UUID: item.UUID, Name: item.Name, FileSize: item.FileSize, Checksum: item.Checksum}, output, policy, cfg.DownloadDir)
}

// saveFile downloads file to output. When output is "", the file is saved under
// its own name in dir, or the current directory when dir is "". It reports the
// name the file was saved under. A terminal on stderr shows the percentage
// downloaded. Ctrl+C or SIGTERM cancels the download.
func saveFile(cmd *cobra.Command, c *sdk.Client, h http.Header, file sdk.File, output string, policy onExisting, dir string) error {
	dest := output
	if dest == "" {
		name, err := defaultDownloadName(file.Name)
		if err != nil {
			return err
		}
		dest = filepath.Join(dir, name)
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	prog := newProgress(cmd.ErrOrStderr(), "downloading "+file.Name, file.FileSize, terminalWriter(cmd.ErrOrStderr()))
	saved, err := downloadFile(ctx, c, h, file, dest, policy, prog)
	prog.finish(err == nil)
	if isUnauthorized(err) {
		return errSessionExpired
	} else if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "downloaded %s (%d bytes)\n", saved, file.FileSize)
	return nil
}

// findFile returns the file at remotePath, a slash-separated path from the root
// such as "Photos/2026/scan.pdf".
func findFile(c *sdk.Client, h http.Header, remotePath string) (sdk.File, error) {
	// Remote paths always use "/", so path is used here rather than filepath.
	dir, name := path.Split(strings.Trim(remotePath, "/"))
	dir = strings.TrimSuffix(dir, "/")
	if name == "" {
		return sdk.File{}, errors.New("a file path is required, such as Photos/2026/scan.pdf")
	}

	folderID, err := resolveFolderPath(c, h, dir)
	if err != nil {
		return sdk.File{}, err
	}

	// SearchFiles matches by name prefix, so keep only the exact name.
	matches, err := c.SearchFiles(h, folderID, name)
	if err != nil {
		return sdk.File{}, fmt.Errorf("unable to search for '%s': %w", name, err)
	}
	var exact []sdk.File
	for _, f := range matches {
		if f.Name == name {
			exact = append(exact, f)
		}
	}
	switch len(exact) {
	case 0:
		return sdk.File{}, fmt.Errorf("no file named '%s' in '/%s'", name, dir)
	case 1:
		return exact[0], nil
	default:
		return sdk.File{}, fmt.Errorf("%d files named '%s' in '/%s'", len(exact), name, dir)
	}
}

// windowsInvalidChars are characters Windows doesn't allow in file names. They
// are replaced on every OS, so a download gets the same name wherever it runs.
const windowsInvalidChars = `<>:"|?*`

// defaultDownloadName is the local file name for a download with no --output.
// The server's name is reduced to its last element, so it can't point outside
// the current directory. A backslash is treated as a separator too, since it
// is one on Windows. The rest is made valid on Windows as well, so a name
// saved on one OS can be copied to another.
func defaultDownloadName(serverName string) (string, error) {
	name := filepath.Base(strings.ReplaceAll(serverName, `\`, "/"))
	if name == "." || name == ".." || name == string(filepath.Separator) {
		return "", fmt.Errorf("the server's file name '%s' can't be used as a local file name; use --output", serverName)
	}

	name = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(windowsInvalidChars, r) {
			return '_'
		}
		return r
	}, name)
	// Windows silently drops trailing dots and spaces, so drop them everywhere
	// to keep the name the same.
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return "", fmt.Errorf("the server's file name '%s' can't be used as a local file name; use --output", serverName)
	}
	if isWindowsDeviceName(name) {
		// CON, NUL and similar names refer to devices on Windows, so they can't be files there.
		name = "_" + name
	}
	return name, nil
}

// isWindowsDeviceName reports whether name, with or without an extension, is a
// device name that Windows reserves.
func isWindowsDeviceName(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	upper := strings.ToUpper(stem)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	// COM1 to COM9 and LPT1 to LPT9.
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) {
		return upper[3] >= '1' && upper[3] <= '9'
	}
	return false
}

// partialPath is the hidden file a download is written to before it is moved
// to dest, so an interrupted download never looks finished.
func partialPath(dest string) string {
	return filepath.Join(filepath.Dir(dest), "."+filepath.Base(dest)+".part")
}

// numberedPath returns dest with " (n)" added before its extension, the way
// file managers name copies: "scan.pdf" becomes "scan (1).pdf".
func numberedPath(dest string, n int) string {
	base := filepath.Base(dest)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		// A name like ".bashrc" has no stem, so its leading dot is part of the name.
		stem, ext = ext, ""
	}
	return filepath.Join(filepath.Dir(dest), fmt.Sprintf("%s (%d)%s", stem, n, ext))
}

// errAlreadyExists is the error for a download that would replace a local file
// and was not allowed to.
func errAlreadyExists(dest string) error {
	return fmt.Errorf("'%s' already exists: drop --no-rename to save under a numbered name, or pass --force to replace it", dest)
}

// downloadFile saves file under dest and returns the name it was saved under,
// which differs from dest when policy renames an existing file. The content is
// written to partialPath(dest) first and moved into place only once it is
// complete and verified, so no saved file is ever partial or corrupt. A failed
// or cancelled download removes its partial file.
func downloadFile(ctx context.Context, c *sdk.Client, h http.Header, file sdk.File, dest string, policy onExisting, prog *progress) (string, error) {
	// Checked before downloading, so a refused download doesn't transfer anything.
	// placeDownload checks again, since the file may appear in the meantime.
	if policy == refuseOnExisting {
		if _, statErr := os.Stat(dest); statErr == nil {
			return "", errAlreadyExists(dest)
		}
	}

	part := partialPath(dest)
	out, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, downloadFileMode)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("a partial download is already at '%s' from an earlier run: remove it to download again", part)
	}
	if err != nil {
		return "", fmt.Errorf("unable to create '%s': %w", part, err)
	}

	saved, err := writeAndPlace(ctx, c, h, file, out, part, dest, policy, prog)
	if err != nil {
		// A second Close after a failed one only reports an error, and the
		// file is removed either way.
		_ = out.Close()
		_ = os.Remove(part)
		return "", err
	}
	return saved, nil
}

// writeAndPlace streams file into out, makes it durable, and moves it from part
// to its final name. It takes ownership of out and closes it.
func writeAndPlace(ctx context.Context, c *sdk.Client, h http.Header, file sdk.File, out *os.File, part, dest string, policy onExisting, prog *progress) (string, error) {
	if err := streamToFile(ctx, c, h, file, out, prog); err != nil {
		return "", err
	}
	if err := out.Sync(); err != nil {
		return "", fmt.Errorf("unable to save '%s': %w", part, err)
	}
	if err := out.Close(); err != nil {
		return "", fmt.Errorf("unable to save '%s': %w", part, err)
	}
	return placeDownload(part, dest, policy)
}

// placeDownload moves the finished partial file at part to a free name for dest
// and returns that name. Under replaceOnExisting, dest is overwritten.
func placeDownload(part, dest string, policy onExisting) (string, error) {
	if policy == replaceOnExisting {
		if err := os.Rename(part, dest); err != nil {
			return "", fmt.Errorf("unable to save '%s': %w", dest, err)
		}
		return dest, nil
	}

	// Claim a name by creating it exclusively, which fails if it is taken, and
	// then rename the finished file over the empty placeholder. Hard links
	// would also refuse existing names, but FAT and exFAT drives, common on USB
	// sticks, don't support them on any OS.
	for n := 0; n <= maxRenameSuffix; n++ {
		candidate := dest
		if n > 0 {
			candidate = numberedPath(dest, n)
		}
		placeholder, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, downloadFileMode)
		if errors.Is(err, fs.ErrExist) {
			if policy == refuseOnExisting {
				return "", errAlreadyExists(dest)
			}
			continue
		}
		if err != nil {
			return "", fmt.Errorf("unable to save '%s': %w", candidate, err)
		}
		if err := placeholder.Close(); err != nil {
			_ = os.Remove(candidate)
			return "", fmt.Errorf("unable to save '%s': %w", candidate, err)
		}
		// Rename replaces the placeholder on every OS, including Windows.
		if err := os.Rename(part, candidate); err != nil {
			_ = os.Remove(candidate)
			return "", fmt.Errorf("unable to save '%s': %w", candidate, err)
		}
		return candidate, nil
	}
	return "", fmt.Errorf("unable to save '%s': every numbered name up to (%d) is taken", dest, maxRenameSuffix)
}

// streamToFile writes the content of file to out and checks it against the
// recorded size and, when the server gave one, its SHA-256. It does not close
// out. Cancelling ctx, such as with Ctrl+C, stops the transfer.
func streamToFile(ctx context.Context, c *sdk.Client, h http.Header, file sdk.File, out io.Writer, prog *progress) error {
	if ctx.Err() != nil {
		return fmt.Errorf("download of '%s' cancelled", file.Name)
	}
	resp, err := c.DownloadFile(h, file.UUID)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	// Closing the body makes the copy fail as soon as ctx is cancelled, rather
	// than waiting for the next read to return.
	stop := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
	defer stop()

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, hasher), io.TeeReader(resp.Body, prog))
	if ctx.Err() != nil {
		return fmt.Errorf("download of '%s' cancelled", file.Name)
	}
	if err != nil {
		return fmt.Errorf("unable to write download of '%s': %w", file.Name, err)
	}
	if n != file.FileSize {
		return fmt.Errorf("download of '%s' was %d bytes, expected %d", file.Name, n, file.FileSize)
	}
	if file.Checksum != "" {
		if got := hex.EncodeToString(hasher.Sum(nil)); got != file.Checksum {
			return fmt.Errorf("download of '%s' does not match the server's checksum: got %s, expected %s", file.Name, got, file.Checksum)
		}
	}
	return nil
}
