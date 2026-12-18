package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/binary141/avenue/sdk"
)

// downloadFileMode is the permission for a downloaded file. Downloads are the
// user's own data, so only the owner can read them.
const downloadFileMode = 0o600

func newDownloadCmd() *cobra.Command {
	var output string

	cmd := &cobra.Command{
		Use:   "download [path]",
		Short: "Download one file, by its path such as Photos/2026/scan.pdf, or browse for it",
		Long: `Download one file from the signed-in account. The path is slash-separated folder
names from the root, ending with the file name. Without a path, a terminal shows
a file browser: enter a number to open a folder or download a file, ".." to go
up, and "q" to cancel. The file is saved in the current directory under its own
name unless --output is given. An existing local file is never overwritten.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return runDownloadBrowse(cmd, output)
			}
			return runDownload(cmd, args[0], output)
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "local path to write the file to (default: the file's name in the current directory)")
	return cmd
}

func runDownload(cmd *cobra.Command, remotePath, output string) error {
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
	return saveFile(cmd, c, h, file, output)
}

// runDownloadBrowse lets the user pick the file to download from a browser.
func runDownloadBrowse(cmd *cobra.Command, output string) error {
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
	return saveFile(cmd, c, h, sdk.File{UUID: item.UUID, Name: item.Name, FileSize: item.FileSize}, output)
}

// saveFile downloads file to output, or to its own name in the current
// directory when output is "", and reports the result. A terminal on stderr
// shows the percentage downloaded.
func saveFile(cmd *cobra.Command, c *sdk.Client, h http.Header, file sdk.File, output string) error {
	dest := output
	if dest == "" {
		var err error
		dest, err = defaultDownloadName(file.Name)
		if err != nil {
			return err
		}
	}

	prog := newProgress(cmd.ErrOrStderr(), "downloading "+file.Name, file.FileSize, terminalWriter(cmd.ErrOrStderr()))
	err := downloadFile(c, h, file, dest, prog)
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
// the current directory.
func defaultDownloadName(serverName string) (string, error) {
	name := filepath.Base(serverName)
	if name == "." || name == ".." || name == string(filepath.Separator) {
		return "", fmt.Errorf("the server's file name '%s' can't be used as a local file name; use --output", serverName)
	}
	return name, nil
}

// downloadFile streams file into a new local file at dest and counts the bytes
// into prog. It refuses to overwrite an existing file. A download that doesn't
// match the file's recorded size is removed, so a partial file is never left
// behind.
func downloadFile(c *sdk.Client, h http.Header, file sdk.File, dest string, prog *progress) (err error) {
	resp, err := c.DownloadFile(h, file.UUID)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, downloadFileMode)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("'%s' already exists: choose another name with --output", dest)
	}
	if err != nil {
		return fmt.Errorf("unable to create '%s': %w", dest, err)
	}

	defer func() {
		if err != nil {
			_ = os.Remove(dest)
		}
	}()

	n, err := io.Copy(out, io.TeeReader(resp.Body, prog))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("unable to write '%s': %w", dest, err)
	}
	if n != file.FileSize {
		return fmt.Errorf("download of '%s' was %d bytes, expected %d", file.Name, n, file.FileSize)
	}
	return nil
}
