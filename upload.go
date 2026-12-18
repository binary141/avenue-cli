package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/binary141/avenue/sdk"
)

// errSessionExpired tells the user to sign in again. The server rejected the
// saved session, so no later upload in the same run can succeed either.
var errSessionExpired = errors.New("the saved session is no longer valid: run 'avenue-cli login' again")

// uploadChunkSize is the size of each upload request. It is smaller than the
// SDK's default so the percentage moves steadily on modest files. The server
// accepts any chunk size.
const uploadChunkSize = 1 << 20

func newUploadCmd() *cobra.Command {
	var folderPath string

	cmd := &cobra.Command{
		Use:   "upload <file>...",
		Short: "Upload files to a folder, the root folder by default",
		Long: `Upload one or more files to a folder of the signed-in account. Each file keeps
its base name. Files are uploaded in chunks, so large files are supported, and a
terminal shows the percentage of each file sent.
Directories and other non-regular files are not uploaded.

Pick the destination with --folder, a slash-separated path of folder names such
as "Photos/2026". Without --folder, a terminal shows a folder browser: enter a
number to open a folder, ".." to go up, "." or Enter to upload into the folder
shown, and "q" to cancel. Without a terminal (a script or piped input), files go
to the root folder.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, paths []string) error {
			return runUpload(cmd, folderPath, paths)
		},
	}
	cmd.Flags().StringVar(&folderPath, "folder", "", "destination folder path, e.g. Photos/2026 (default: browse on a terminal, otherwise the root folder)")
	return cmd
}

func runUpload(cmd *cobra.Command, folderPath string, paths []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	c := sdk.NewClient(cfg.Server)
	h := authHeader(cfg.SessionID)

	parent, err := chooseFolder(cmd, c, h, folderPath)
	if isUnauthorized(err) {
		return errSessionExpired
	}
	if err != nil {
		return err
	}

	showProgress := terminalWriter(cmd.ErrOrStderr())
	failed := 0
	for _, p := range paths {
		f, err := uploadFile(c, h, p, parent, cmd.ErrOrStderr(), showProgress)
		if isUnauthorized(err) {
			return errSessionExpired
		}
		if err != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "error: unable to upload '%s': %v\n", p, err)
			failed++
			continue
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "uploaded %s (%s)\n", f.Name, f.UUID)
	}

	if failed > 0 {
		return fmt.Errorf("%d of %d files failed to upload", failed, len(paths))
	}
	return nil
}

// uploadFile sends the file at path into the folder parent, a folder UUID, or
// "" for the root folder. The server records it under its base name. When
// showProgress is true, the percentage sent is drawn to out.
func uploadFile(c *sdk.Client, h http.Header, path, parent string, out io.Writer, showProgress bool) (sdk.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return sdk.File{}, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return sdk.File{}, err
	}
	if !info.Mode().IsRegular() {
		return sdk.File{}, errors.New("not a regular file")
	}

	name := filepath.Base(path)
	prog := newProgress(out, "uploading "+name, info.Size(), showProgress)
	uploaded, err := uploadInChunks(c, h, name, f, info.Size(), parent, prog)
	prog.finish(err == nil)
	return uploaded, err
}

// uploadInChunks sends data in uploadChunkSize pieces, as the SDK's
// UploadFileChunked does, and reports each piece to prog.
func uploadInChunks(c *sdk.Client, h http.Header, name string, data io.ReaderAt, size int64, parent string, prog *progress) (sdk.File, error) {
	session, err := c.InitUpload(h, sdk.InitUploadRequest{Name: name, Size: size, Parent: parent})
	if err != nil {
		return sdk.File{}, err
	}

	for session.BytesReceived < size {
		start := session.BytesReceived
		end := min(start+uploadChunkSize, size)
		session, err = c.UploadChunk(h, session.UploadID, start, end, size, io.NewSectionReader(data, start, end-start))
		if err != nil {
			return sdk.File{}, err
		}
		if session.BytesReceived == start {
			return sdk.File{}, fmt.Errorf("chunk at offset %d was not accepted", start)
		}
		prog.set(session.BytesReceived)
	}
	return c.CompleteUpload(h, session.UploadID)
}
