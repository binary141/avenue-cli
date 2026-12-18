package main

import (
	"archive/zip"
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
		Short: "Download a file, or a folder as a zip archive, by its path, or browse for a file",
		Long: `Download a file, or a folder as a zip archive, from the signed-in account. The path
is slash-separated folder names from the root, ending with the file or folder
name. A folder and its subfolders are saved as one zip named after the folder,
such as 2026.zip for Photos/2026. A trailing "/" names a folder, as in Photos/2026/. Without a path, a terminal shows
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
			policy := policyFromFlags(force, noRename)
			if len(args) == 0 {
				return runDownloadBrowse(cmd, output, policy)
			}
			return runDownload(cmd, args[0], output, policy)
		},
	}
	addSaveFlags(cmd, &output, &force, &noRename)
	return cmd
}

// addSaveFlags adds the flags that choose where a download is saved and what
// happens when that file already exists. it is shared by the download commands.
func addSaveFlags(cmd *cobra.Command, output *string, force, noRename *bool) {
	cmd.Flags().StringVarP(output, "output", "o", "", "local path to write the file to (default: the file's name in the download directory, or the current directory)")
	cmd.Flags().BoolVar(force, "force", false, "replace the local file if it already exists")
	cmd.Flags().BoolVar(noRename, "no-rename", false, "fail if the local file already exists, instead of saving under a numbered name")
}

// policyFromFlags returns the policy for --force and --no-rename. --force takes
// precedence when both are given.
func policyFromFlags(force, noRename bool) onExisting {
	policy := renameOnExisting
	if noRename {
		policy = refuseOnExisting
	}
	if force {
		policy = replaceOnExisting
	}
	return policy
}

// unknownSize is the size of a transfer whose length the server doesn't say in
// advance. Its size can't be checked, so the finished file is verified another
// way.
const unknownSize int64 = -1

// transfer is one download: where its bytes come from, and what they must match.
type transfer struct {
	// name is the server's name for the result. It is used for the default local
	// name and in messages.
	name string
	// fetch starts the download. The caller closes the response body.
	fetch func() (*http.Response, error)
	// size is the expected byte count, or unknownSize.
	size int64
	// checksum is the expected hex SHA-256, or "" when the server gave none.
	checksum string
	// verify checks the finished file at a path, or is nil.
	verify func(path string) error
}

// fileTransfer is the transfer of one file from the account.
func fileTransfer(c *sdk.Client, h http.Header, file sdk.File) transfer {
	return transfer{
		name:     file.Name,
		fetch:    func() (*http.Response, error) { return c.DownloadFile(h, file.UUID) },
		size:     file.FileSize,
		checksum: file.Checksum,
	}
}

// folderZipTransfer is the transfer of a folder and everything in it, as a zip
// archive named name. The server streams the archive, so its size isn't known
// in advance, and the finished file is checked as a zip instead.
func folderZipTransfer(c *sdk.Client, h http.Header, folderID, name string) transfer {
	return transfer{
		name: name,
		fetch: func() (*http.Response, error) {
			return c.DownloadFilesZip(h, sdk.DownloadFilesZipRequest{FolderIDs: []string{folderID}})
		},
		size:   unknownSize,
		verify: verifyZip,
	}
}

// verifyZip reads the archive's central directory. A download cut short before
// the end of the archive fails here, so an incomplete zip is never saved.
func verifyZip(path string) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("the download is not a complete zip archive: %w", err)
	}
	return zr.Close()
}

func runDownload(cmd *cobra.Command, remotePath, output string, policy onExisting) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	c := sdk.NewClient(cfg.Server)
	h := authHeader(cfg.SessionID)

	t, err := remoteTransfer(c, h, remotePath)
	if isUnauthorized(err) {
		return errSessionExpired
	}
	if err != nil {
		return err
	}
	return saveTo(cmd, t, output, policy, cfg.DownloadDir)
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

	t, err := browseDownload(c, h, newPrompter(cmd.InOrStdin(), cmd.ErrOrStderr()))
	if isUnauthorized(err) {
		return errSessionExpired
	}
	if err != nil {
		return err
	}
	return saveTo(cmd, t, output, policy, cfg.DownloadDir)
}

// saveTo downloads t to output. When output is "", it is saved under its default
// name in dir, or the current directory when dir is "". It reports the name the
// download was saved under. A terminal on stderr shows progress. Ctrl+C or
// SIGTERM cancels the download.
func saveTo(cmd *cobra.Command, t transfer, output string, policy onExisting, dir string) error {
	dest := output
	if dest == "" {
		name, err := defaultDownloadName(t.name)
		if err != nil {
			return err
		}
		dest = filepath.Join(dir, name)
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	prog := newProgress(cmd.ErrOrStderr(), "downloading "+t.name, t.size, terminalWriter(cmd.ErrOrStderr()))
	saved, err := saveTransfer(ctx, t, dest, policy, prog)
	prog.finish(err == nil)
	if isUnauthorized(err) {
		return errSessionExpired
	} else if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "downloaded %s (%d bytes)\n", saved, prog.done)
	return nil
}

// remoteTransfer returns the transfer for remotePath, a slash-separated path from
// the root. It names either a file, or a folder that is downloaded as a zip
// archive. A trailing "/" names a folder. Without one, the path names a file if
// there is one, and a folder otherwise. A file and a folder with the same name
// are ambiguous without the trailing "/".
func remoteTransfer(c *sdk.Client, h http.Header, remotePath string) (transfer, error) {
	trimmed := strings.Trim(remotePath, "/")
	if trimmed == "" {
		return transfer{}, errors.New("a path is required, such as Photos/2026/scan.pdf for a file or Photos/2026/ for a folder")
	}
	// Remote paths always use "/", so path is used here rather than filepath.
	dir, name := path.Split(trimmed)
	dir = strings.TrimSuffix(dir, "/")
	parentID, err := resolveFolderPath(c, h, dir)
	if err != nil {
		return transfer{}, err
	}

	wantFolder := strings.HasSuffix(remotePath, "/")
	var files []sdk.File
	if !wantFolder {
		files, err = exactFiles(c, h, parentID, name)
		if err != nil {
			return transfer{}, err
		}
	}
	folders, err := exactFolders(c, h, parentID, name)
	if err != nil {
		return transfer{}, err
	}

	if wantFolder && len(folders) == 0 {
		return transfer{}, fmt.Errorf("no folder named '%s' in '/%s'", name, dir)
	}
	switch {
	case len(files) == 1 && len(folders) == 0:
		return fileTransfer(c, h, files[0]), nil
	case len(files) == 1:
		return transfer{}, fmt.Errorf("both a file and a folder are named '%s' in '/%s': add a trailing / to download the folder", name, dir)
	case len(files) > 1:
		return transfer{}, fmt.Errorf("%d files named '%s' in '/%s'", len(files), name, dir)
	case len(folders) == 1:
		return folderZipTransfer(c, h, folders[0].UUID, name+".zip"), nil
	case len(folders) > 1:
		return transfer{}, fmt.Errorf("%d folders named '%s' in '/%s'", len(folders), name, dir)
	default:
		return transfer{}, fmt.Errorf("no file or folder named '%s' in '/%s'", name, dir)
	}
}

// exactFiles returns the files in folderID named exactly name.
func exactFiles(c *sdk.Client, h http.Header, folderID, name string) ([]sdk.File, error) {
	// SearchFiles matches by name prefix, so keep only the exact name.
	matches, err := c.SearchFiles(h, folderID, name)
	if err != nil {
		return nil, fmt.Errorf("unable to search for '%s': %w", name, err)
	}
	var exact []sdk.File
	for _, f := range matches {
		if f.Name == name {
			exact = append(exact, f)
		}
	}
	return exact, nil
}

// exactFolders returns the folders in folderID named exactly name.
func exactFolders(c *sdk.Client, h http.Header, folderID, name string) ([]sdk.FolderItem, error) {
	items, err := listItems(c, h, folderID, sdk.FolderItemTypeFolder)
	if err != nil {
		return nil, fmt.Errorf("unable to list folders for '%s': %w", name, err)
	}
	var exact []sdk.FolderItem
	for _, f := range items {
		if f.Name == name {
			exact = append(exact, f)
		}
	}
	return exact, nil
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

// saveTransfer saves t under dest and returns the name it was saved under, which
// differs from dest when policy renames an existing file. The content is written
// to partialPath(dest) first and moved into place only once it is complete and
// verified, so no saved file is ever partial or corrupt. A failed or cancelled
// download removes its partial file.
func saveTransfer(ctx context.Context, t transfer, dest string, policy onExisting, prog *progress) (string, error) {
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

	saved, err := writeAndPlace(ctx, t, out, part, dest, policy, prog)
	if err != nil {
		// A second Close after a failed one only reports an error, and the
		// file is removed either way.
		_ = out.Close()
		_ = os.Remove(part)
		return "", err
	}
	return saved, nil
}

// writeAndPlace streams t into out, checks it, makes it durable, and moves it
// from part to its final name. It takes ownership of out and closes it.
func writeAndPlace(ctx context.Context, t transfer, out *os.File, part, dest string, policy onExisting, prog *progress) (string, error) {
	if err := streamToFile(ctx, t, out, prog); err != nil {
		return "", err
	}
	if err := out.Sync(); err != nil {
		return "", fmt.Errorf("unable to save '%s': %w", part, err)
	}
	if err := out.Close(); err != nil {
		return "", fmt.Errorf("unable to save '%s': %w", part, err)
	}
	if t.verify != nil {
		if err := t.verify(part); err != nil {
			return "", err
		}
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

// streamToFile writes the content of t to out and checks it against the expected
// size and, when the server gave one, its SHA-256. It does not close out.
// Cancelling ctx, such as with Ctrl+C, stops the transfer.
func streamToFile(ctx context.Context, t transfer, out io.Writer, prog *progress) error {
	if ctx.Err() != nil {
		return fmt.Errorf("download of '%s' cancelled", t.name)
	}
	resp, err := t.fetch()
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
		return fmt.Errorf("download of '%s' cancelled", t.name)
	}
	if err != nil {
		return fmt.Errorf("unable to write download of '%s': %w", t.name, err)
	}
	if t.size != unknownSize && n != t.size {
		return fmt.Errorf("download of '%s' was %d bytes, expected %d", t.name, n, t.size)
	}
	if t.checksum != "" {
		if got := hex.EncodeToString(hasher.Sum(nil)); got != t.checksum {
			return fmt.Errorf("download of '%s' does not match the server's checksum: got %s, expected %s", t.name, got, t.checksum)
		}
	}
	return nil
}
