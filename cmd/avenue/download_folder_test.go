package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// zipArchive builds a zip archive holding the given files, keyed by entry name.
func zipArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// zipEntries returns the content of every entry in the zip file at path.
func zipEntries(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open zip %s: %v", path, err)
	}
	defer func() { _ = zr.Close() }()

	entries := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read entry %s: %v", f.Name, err)
		}
		entries[f.Name] = string(b)
	}
	return entries
}

func TestDownloadFolderSavesZipNamedAfterFolder(t *testing.T) {
	srv, fake := newDownloadServer(t)
	fake.zips = map[string][]byte{"p1b": zipArchive(t, map[string]string{
		"scan.pdf":       "pdf-bytes",
		"more/notes.txt": "hello",
	})}
	dir := t.TempDir()
	t.Chdir(dir)

	out, err := runCLI(t, srv.URL, "download", "Photos/2026/")
	if err != nil {
		t.Fatalf("download: %v", err)
	}

	zipPath := filepath.Join(dir, "2026.zip")
	want := map[string]string{"scan.pdf": "pdf-bytes", "more/notes.txt": "hello"}
	got := zipEntries(t, zipPath)
	if len(got) != len(want) || got["scan.pdf"] != want["scan.pdf"] || got["more/notes.txt"] != want["more/notes.txt"] {
		t.Errorf("zip entries = %v, want %v", got, want)
	}
	if !strings.HasPrefix(out, "downloaded 2026.zip (") {
		t.Errorf("stdout = %q, want a downloaded line for 2026.zip", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".2026.zip.part")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("partial file still exists after a completed download: %v", err)
	}
}

func TestDownloadFolderRejectsIncompleteArchive(t *testing.T) {
	srv, fake := newDownloadServer(t)
	archive := zipArchive(t, map[string]string{"scan.pdf": "pdf-bytes"})
	// Cut the archive short, as a dropped connection would, so its central
	// directory at the end is missing.
	fake.zips = map[string][]byte{"p1b": archive[:len(archive)/2]}
	dest := filepath.Join(t.TempDir(), "2026.zip")

	_, err := runCLI(t, srv.URL, "download", "Photos/2026/", "-o", dest)
	if err == nil || !strings.Contains(err.Error(), "not a complete zip archive") {
		t.Fatalf("download error = %v, want an incomplete archive error", err)
	}
	for _, p := range []string{dest, partialPath(dest)} {
		if _, statErr := os.Stat(p); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s exists after a failed download: %v", p, statErr)
		}
	}
}

func TestDownloadFolderNeedsFolderPath(t *testing.T) {
	srv, _ := newDownloadServer(t)
	t.Chdir(t.TempDir())

	_, err := runCLI(t, srv.URL, "download", "/")
	if err == nil || !strings.Contains(err.Error(), "a path is required") {
		t.Fatalf("download error = %v, want a path error", err)
	}
}

func TestDownloadFolderMissingFolderFails(t *testing.T) {
	srv, _ := newDownloadServer(t)
	t.Chdir(t.TempDir())

	_, err := runCLI(t, srv.URL, "download", "Photos/2027/")
	if err == nil || !strings.Contains(err.Error(), "no folder named '2027'") {
		t.Fatalf("download error = %v, want a missing-folder error", err)
	}
}

func TestProgressShowsBytesWhenSizeUnknown(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newProgress(&out, "downloading 2026.zip", unknownSize, true)

	p.set(2048)
	p.set(2048) // same text: no redraw
	p.finish(true)

	want := "\rdownloading 2026.zip 2.0 KB\n"
	if out.String() != want {
		t.Errorf("progress output = %q, want %q", out.String(), want)
	}
}

func TestDownloadBareFolderNameZipsFolder(t *testing.T) {
	srv, fake := newDownloadServer(t)
	fake.zips = map[string][]byte{"p1b": zipArchive(t, map[string]string{"scan.pdf": "pdf-bytes"})}
	dir := t.TempDir()
	t.Chdir(dir)

	if _, err := runCLI(t, srv.URL, "download", "Photos/2026"); err != nil {
		t.Fatalf("download: %v", err)
	}
	if got := zipEntries(t, filepath.Join(dir, "2026.zip")); got["scan.pdf"] != "pdf-bytes" {
		t.Errorf("zip entries = %v, want scan.pdf", got)
	}
}

func TestDownloadNameThatIsFileAndFolderNeedsTrailingSlash(t *testing.T) {
	srv, fake := newDownloadServer(t)
	// A file named like the folder, in the same parent folder.
	fake.files["p1"] = []sdk.File{{UUID: "f-2026-file", Name: "2026", FileSize: 3}}
	fake.content["f-2026-file"] = "abc"
	fake.zips = map[string][]byte{"p1b": zipArchive(t, map[string]string{"scan.pdf": "pdf-bytes"})}
	dir := t.TempDir()
	t.Chdir(dir)

	_, err := runCLI(t, srv.URL, "download", "Photos/2026")
	if err == nil || !strings.Contains(err.Error(), "both a file and a folder") {
		t.Fatalf("download error = %v, want an ambiguity error", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "2026")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("a file was saved for an ambiguous name: %v", statErr)
	}

	if _, err := runCLI(t, srv.URL, "download", "Photos/2026/"); err != nil {
		t.Fatalf("download with trailing slash: %v", err)
	}
	if got := zipEntries(t, filepath.Join(dir, "2026.zip")); got["scan.pdf"] != "pdf-bytes" {
		t.Errorf("zip entries = %v, want scan.pdf", got)
	}
}
