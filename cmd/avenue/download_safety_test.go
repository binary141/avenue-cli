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
	_, err := saveTransfer(ctx, fileTransfer(sdk.NewClient(srv.URL), authHeader("abc"), file), dest, renameOnExisting, newProgress(os.Stderr, "", file.FileSize, false))
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("saveTransfer error = %v, want a cancelled error", err)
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

func TestDownloadRenamesWhenDestinationExists(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dir := t.TempDir()
	dest := filepath.Join(dir, "scan.pdf")
	if err := os.WriteFile(dest, []byte("keep me"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}

	out, err := runCLI(t, srv.URL, "download", "Photos/2026/scan.pdf", "-o", dest)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	assertFileContent(t, dest, "keep me")
	assertFileContent(t, filepath.Join(dir, "scan (1).pdf"), "pdf-bytes")
	if want := "downloaded " + filepath.Join(dir, "scan (1).pdf") + " (9 bytes)"; !strings.Contains(out, want) {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestDownloadRenameSkipsTakenNumbers(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dir := t.TempDir()
	dest := filepath.Join(dir, "notes.txt")
	for _, name := range []string{"notes.txt", "notes (1).txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("taken"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	if _, err := runCLI(t, srv.URL, "download", "notes.txt", "-o", dest); err != nil {
		t.Fatalf("download: %v", err)
	}
	assertFileContent(t, filepath.Join(dir, "notes (2).txt"), "hello notes")
}

func TestNumberedPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		dest string
		want string
	}{
		{dest: "scan.pdf", want: "scan (1).pdf"},
		{dest: filepath.Join("out", "archive.tar.gz"), want: filepath.Join("out", "archive.tar (1).gz")},
		{dest: "README", want: "README (1)"},
		{dest: ".bashrc", want: ".bashrc (1)"},
	}
	for _, tt := range tests {
		if got := numberedPath(tt.dest, 1); got != tt.want {
			t.Errorf("numberedPath(%q, 1) = %q, want %q", tt.dest, got, tt.want)
		}
	}
}

func TestDownloadForceWinsOverNoRename(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(dest, []byte("old copy"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}

	if _, err := runCLI(t, srv.URL, "download", "Photos/2026/scan.pdf", "-o", dest, "--force", "--no-rename"); err != nil {
		t.Fatalf("download: %v", err)
	}
	assertFileContent(t, dest, "pdf-bytes")
}

func TestDefaultDownloadNameIsValidOnEveryOS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "invalid Windows characters", in: `a:b?*.txt`, want: "a_b__.txt"},
		{name: "quotes and pipes", in: `say "hi" | run.txt`, want: "say _hi_ _ run.txt"},
		{name: "control character", in: "bad\x01name.txt", want: "bad_name.txt"},
		{name: "trailing dot and space", in: "report. ", want: "report"},
		{name: "reserved device name", in: "CON.txt", want: "_CON.txt"},
		{name: "reserved device name without extension", in: "lpt9", want: "_lpt9"},
		{name: "similar but allowed name", in: "COM10.txt", want: "COM10.txt"},
		{name: "only dots", in: "...", wantErr: true},
		{name: "only invalid characters and dots", in: `: .`, want: "_"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := defaultDownloadName(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("defaultDownloadName(%q) = %q, want an error", tt.in, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("defaultDownloadName(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
}
