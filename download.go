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

	"github.com/binary141/avenue-cli/logger"
	"github.com/binary141/avenue/sdk"
)

// downloadFileMode is the permission for a downloaded file. Downloads are the
// user's own data, so only the owner can read them.
const downloadFileMode = 0o600

func newDownloadCmd() *cobra.Command {
	var output string
	var force bool

	cmd := &cobra.Command{
		Use:   "download [path]",
		Short: "Download one file, by its path such as Photos/2026/scan.pdf, or browse for it",
		Long: `Download one file from the signed-in account. The path is slash-separated folder
names from the root, ending with the file name. Without a path, a terminal shows
a file browser: enter a number to open a folder or download a file, ".." to go
up, and "q" to cancel. The file is saved in the current directory under its own
name unless --output is given.

An existing local file is never overwritten unless --force is given. The download
is written to a hidden ".name.part" file and renamed into place only once it has
the recorded size and checksum, so an interrupted download never looks finished.
Ctrl+C removes the partial file.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return runDownloadBrowse(cmd, output, force)
			}
			return runDownload(cmd, args[0], output, force)
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "local path to write the file to (default: the file's name in the current directory)")
	cmd.Flags().BoolVar(&force, "force", false, "replace the local file if it already exists")
	return cmd
}

func runDownload(cmd *cobra.Command, remotePath, output string, force bool) error {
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
	return saveFile(cmd, c, h, file, output, force)
}

// runDownloadBrowse lets the user pick the file to download from a browser.
func runDownloadBrowse(cmd *cobra.Command, output string, force bool) error {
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
	return saveFile(cmd, c, h, sdk.File{UUID: item.UUID, Name: item.Name, FileSize: item.FileSize, Checksum: item.Checksum}, output, force)
}

// saveFile downloads file to output, or to its own name in the current
// directory when output is "", and reports the result. A terminal on stderr
// shows the percentage downloaded. Ctrl+C or SIGTERM cancels the download.
func saveFile(cmd *cobra.Command, c *sdk.Client, h http.Header, file sdk.File, output string, force bool) error {
	dest := output
	if dest == "" {
		var err error
		dest, err = defaultDownloadName(file.Name)
		if err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	prog := newProgress(cmd.ErrOrStderr(), "downloading "+file.Name, file.FileSize, terminalWriter(cmd.ErrOrStderr()))
	err := downloadFile(ctx, c, h, file, dest, force, prog)
	prog.finish(err == nil)
	if isUnauthorized(err) {
		return errSessionExpired
	} else if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "downloaded %s (%d bytes)\n", dest, file.FileSize)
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

// defaultDownloadName is the local file name for a download with no --output.
// The server's name is reduced to its last element, so it can't point outside
// the current directory. A backslash is treated as a separator too, since it
// is one on Windows.
func defaultDownloadName(serverName string) (string, error) {
	name := filepath.Base(strings.ReplaceAll(serverName, `\`, "/"))
	if name == "." || name == ".." || name == string(filepath.Separator) {
		return "", fmt.Errorf("the server's file name '%s' can't be used as a local file name; use --output", serverName)
	}
	return name, nil
}

// partialPath is the hidden file a download is written to before it is renamed
// to dest, so an interrupted download never looks finished.
func partialPath(dest string) string {
	return filepath.Join(filepath.Dir(dest), "."+filepath.Base(dest)+".part")
}

// downloadFile saves file to dest, counting the bytes into prog. The content is
// written to partialPath(dest) first and renamed to dest only once it is
// complete and verified, so dest never holds a partial or corrupt download.
// Without force, an existing dest is kept. A failed or cancelled download
// removes its partial file.
func downloadFile(ctx context.Context, c *sdk.Client, h http.Header, file sdk.File, dest string, force bool, prog *progress) (err error) {
	if !force {
		if _, statErr := os.Stat(dest); statErr == nil {
			return fmt.Errorf("'%s' already exists: choose another name with --output, or pass --force to replace it", dest)
		}
	}

	part := partialPath(dest)
	out, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, downloadFileMode)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("a partial download is already at '%s' from an earlier run: remove it to download again", part)
	}
	if err != nil {
		return fmt.Errorf("unable to create '%s': %w", part, err)
	}
	defer func() {
		if err != nil {
			// A second Close after a failed one only reports an error, and the
			// file is removed either way.
			_ = out.Close()
			_ = os.Remove(part)
		}
	}()

	if err := streamToFile(ctx, c, h, file, out, prog); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("unable to save '%s': %w", part, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("unable to save '%s': %w", part, err)
	}

	if force {
		if err := os.Rename(part, dest); err != nil {
			return fmt.Errorf("unable to save '%s': %w", dest, err)
		}
		return nil
	}
	// Unlike a rename, a hard link fails when dest exists, so a file created
	// after the check at the top is never replaced.
	if err := os.Link(part, dest); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("'%s' already exists: choose another name with --output, or pass --force to replace it", dest)
	} else if err != nil {
		return fmt.Errorf("unable to save '%s': %w", dest, err)
	}
	if err := os.Remove(part); err != nil {
		// dest is already complete, so only the leftover temporary name is affected.
		logger.Warnf("unable to remove partial file '%s' after download: %v", part, err)
	}
	return nil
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
