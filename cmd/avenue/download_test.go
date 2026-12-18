package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// downloadFake serves the file search and file download endpoints from memory.
type downloadFake struct {
	// files maps a folder UUID ("" for the root) to the files in it.
	files map[string][]sdk.File
	// content maps a file UUID to the bytes the download returns.
	content map[string]string
	// reject answers every request with 401, as an expired session would.
	reject bool
	// zips maps a folder UUID to the archive a folder download returns.
	zips map[string][]byte
}

func (d *downloadFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.reject {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if folderID, prefix, ok := parseSearchPath(r.URL.Path); ok && r.Method == http.MethodGet {
		// Like the server, match by name prefix.
		matches := []sdk.File{}
		for _, f := range d.files[folderID] {
			if strings.HasPrefix(f.Name, prefix) {
				matches = append(matches, f)
			}
		}
		_ = json.NewEncoder(w).Encode(matches)
		return
	}

	if id, ok := strings.CutPrefix(r.URL.Path, "/v1/file/"); ok && r.Method == http.MethodGet {
		body, found := d.content[id]
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
		return
	}

	// Folder downloads are streamed by the server, so no Content-Length is sent.
	if r.URL.Path == "/v1/files/zip" && r.Method == http.MethodGet {
		body, found := d.zips[r.URL.Query().Get("folderIds")]
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(body)
		return
	}

	w.WriteHeader(http.StatusNotFound)
}

// parseSearchPath splits a file search path into its folder UUID ("" for the
// root) and the name prefix. It reports false for paths that aren't searches.
func parseSearchPath(p string) (folderID, prefix string, ok bool) {
	rest, found := strings.CutPrefix(p, "/v1/folder/")
	if !found {
		return "", "", false
	}
	if name, ok := strings.CutPrefix(rest, "files/"); ok {
		return "", name, true
	}
	if i := strings.Index(rest, "/files/"); i >= 0 {
		return rest[:i], rest[i+len("/files/"):], true
	}
	return "", "", false
}

// newDownloadServer serves this tree:
//
//	/notes.txt                 "hello notes"
//	/Photos/2026/scan.pdf      "pdf-bytes"
//	/Photos/2026/scan.pdf.old  "old scan"   (shares the "scan.pdf" prefix)
//	/Photos/2026/short.txt     recorded as 99 bytes but only 3 are served
//	/Photos/2026/bad.txt       right size, but the recorded checksum is of other content
//
// notes.txt and scan.pdf record their real checksums.
func newDownloadServer(t *testing.T) (*httptest.Server, *downloadFake) {
	t.Helper()
	fake := &downloadFake{
		files: map[string][]sdk.File{
			"": {
				{UUID: "f-notes", Name: "notes.txt", FileSize: int64(len("hello notes")), Checksum: sha256Hex("hello notes")},
			},
			"p1b": {
				{UUID: "f-scan", Name: "scan.pdf", FileSize: int64(len("pdf-bytes")), Checksum: sha256Hex("pdf-bytes")},
				{UUID: "f-old", Name: "scan.pdf.old", FileSize: int64(len("old scan"))},
				{UUID: "f-short", Name: "short.txt", FileSize: 99},
				{UUID: "f-bad", Name: "bad.txt", FileSize: 3, Checksum: sha256Hex("not abc")},
			},
		},
		content: map[string]string{
			"f-notes": "hello notes",
			"f-scan":  "pdf-bytes",
			"f-old":   "old scan",
			"f-short": "abc",
			"f-bad":   "abc",
		},
	}
	tree := &folderTree{children: map[string][]sdk.FolderItem{
		"":   {folder("p1", "Photos")},
		"p1": {folder("p1b", "2026")},
	}}

	mux := http.NewServeMux()
	mux.Handle("/v1/folder/list/", tree)
	mux.Handle("/", fake)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, fake
}

func TestDownloadRootFileToCurrentDirectory(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dir := t.TempDir()
	t.Chdir(dir)

	if _, err := runCLI(t, srv.URL, "download", "notes.txt"); err != nil {
		t.Fatalf("download: %v", err)
	}
	assertFileContent(t, filepath.Join(dir, "notes.txt"), "hello notes")
}

func TestDownloadNestedPathToOutputPicksExactName(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "copy.pdf")

	out, err := runCLI(t, srv.URL, "download", "Photos/2026/scan.pdf", "-o", dest)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	assertFileContent(t, dest, "pdf-bytes")
	if !strings.Contains(out, "downloaded "+dest+" (9 bytes)") {
		t.Errorf("stdout = %q, want a downloaded line for %s", out, dest)
	}
}

func TestDownloadMissingFileFails(t *testing.T) {
	srv, _ := newDownloadServer(t)
	t.Chdir(t.TempDir())

	_, err := runCLI(t, srv.URL, "download", "nope.txt")
	if err == nil || !strings.Contains(err.Error(), "no file or folder named 'nope.txt' in '/'") {
		t.Fatalf("download error = %v, want a missing-file error", err)
	}
	if _, statErr := os.Stat("nope.txt"); statErr == nil {
		t.Error("a file was created for a missing download")
	}
}

func TestDownloadRefusesToOverwrite(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(dest, []byte("keep me"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}

	_, err := runCLI(t, srv.URL, "download", "notes.txt", "-o", dest, "--no-rename")
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("download error = %v, want an already-exists error", err)
	}
	assertFileContent(t, dest, "keep me")
}

func TestDownloadSizeMismatchRemovesPartialFile(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "short.txt")

	_, err := runCLI(t, srv.URL, "download", "Photos/2026/short.txt", "-o", dest)
	if err == nil || !strings.Contains(err.Error(), "expected 99") {
		t.Fatalf("download error = %v, want a size mismatch", err)
	}
	if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("partial file still exists after a failed download: %v", statErr)
	}
}

func TestDownloadRejectedSessionAsksToLogin(t *testing.T) {
	srv, fake := newDownloadServer(t)
	fake.reject = true
	t.Chdir(t.TempDir())

	if _, err := runCLI(t, srv.URL, "download", "notes.txt"); !errors.Is(err, errSessionExpired) {
		t.Fatalf("download error = %v, want errSessionExpired", err)
	}
}

func TestDefaultDownloadNameIsSafe(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "plain name", in: "scan.pdf", want: "scan.pdf"},
		{name: "path parts are dropped", in: "../../etc/passwd", want: "passwd"},
		{name: "dot", in: ".", wantErr: true},
		{name: "dot dot", in: "..", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := defaultDownloadName(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("defaultDownloadName(%q) = %q, want error", tc.in, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("defaultDownloadName(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
}
