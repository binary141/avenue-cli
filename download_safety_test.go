package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// sha256Hex is the checksum format the server records for a file.
func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestDownloadLeavesNoPartialFile(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dir := t.TempDir()
	t.Chdir(dir)

	if _, err := runCLI(t, srv.URL, "download", "notes.txt"); err != nil {
		t.Fatalf("download: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".notes.txt.part")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("partial file still exists after a completed download: %v", err)
	}
}

func TestDownloadChecksumMismatchRemovesFiles(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "bad.txt")

	_, err := runCLI(t, srv.URL, "download", "Photos/2026/bad.txt", "-o", dest)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("download error = %v, want a checksum mismatch", err)
	}
	for _, p := range []string{dest, partialPath(dest)} {
		if _, statErr := os.Stat(p); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s still exists after a failed download: %v", p, statErr)
		}
	}
}

func TestDownloadForceReplacesExistingFile(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(dest, []byte("old copy"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}

	if _, err := runCLI(t, srv.URL, "download", "Photos/2026/scan.pdf", "-o", dest, "--force"); err != nil {
		t.Fatalf("download --force: %v", err)
	}
	assertFileContent(t, dest, "pdf-bytes")
}

func TestDownloadStalePartialFileBlocksDownload(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "scan.pdf")
	stale := partialPath(dest)
	if err := os.WriteFile(stale, []byte("from an earlier run"), 0o600); err != nil {
		t.Fatalf("write stale partial file: %v", err)
	}

	_, err := runCLI(t, srv.URL, "download", "Photos/2026/scan.pdf", "-o", dest)
	if err == nil || !strings.Contains(err.Error(), "partial download") {
		t.Fatalf("download error = %v, want a stale partial file error", err)
	}
	if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("destination was created despite the stale partial file: %v", statErr)
	}
	assertFileContent(t, stale, "from an earlier run")
}

func TestDownloadCancelledLeavesNothing(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "scan.pdf")
	file := sdk.File{UUID: "f-scan", Name: "scan.pdf", FileSize: int64(len("pdf-bytes")), Checksum: sha256Hex("pdf-bytes")}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := downloadFile(ctx, sdk.NewClient(srv.URL), authHeader("abc"), file, dest, false, newProgress(os.Stderr, "", file.FileSize, false))
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("downloadFile error = %v, want a cancelled error", err)
	}
	for _, p := range []string{dest, partialPath(dest)} {
		if _, statErr := os.Stat(p); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s exists after a cancelled download: %v", p, statErr)
		}
	}
}

func TestDefaultDownloadNameStripsBackslashPaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{in: `..\..\evil.sh`, want: "evil.sh"},
		{in: `photos\scan.pdf`, want: "scan.pdf"},
	}
	for _, tt := range tests {
		got, err := defaultDownloadName(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("defaultDownloadName(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}
