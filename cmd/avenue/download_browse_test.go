package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

// file is a file item with the fields the browser reads.
func file(uuid, name string, size int64) sdk.FolderItem {
	return sdk.FolderItem{Type: sdk.FolderItemTypeFile, UUID: uuid, Name: name, FileSize: size}
}

// newBrowseServer serves this tree, where folders are listed before files:
//
//	/Photos/2026/scan.pdf  "pdf-bytes"
//	/notes.txt             "hello notes"
func newBrowseServer(t *testing.T) *httptest.Server {
	t.Helper()
	tree := &folderTree{children: map[string][]sdk.FolderItem{
		"":    {folder("p1", "Photos"), file("f-notes", "notes.txt", 11)},
		"p1":  {folder("p1b", "2026")},
		"p1b": {file("f-scan", "scan.pdf", 9)},
	}}
	content := &downloadFake{content: map[string]string{
		"f-scan":  "pdf-bytes",
		"f-notes": "hello notes",
	}}

	mux := http.NewServeMux()
	mux.Handle("/v1/folder/list/", tree)
	mux.Handle("/", content)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestBrowseDownloadPicksFileInNestedFolder(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	c := sdk.NewClient(srv.URL)
	h := authHeader("abc")
	var out bytes.Buffer

	// 1 opens Photos, 1 opens 2026, 1 picks scan.pdf.
	chosen, err := browseDownload(c, h, newPrompter(strings.NewReader("1\n1\n1\n"), &out))
	if err != nil {
		t.Fatalf("browseDownload: %v", err)
	}
	if chosen.name != "scan.pdf" {
		t.Fatalf("browseDownload chose %q, want scan.pdf", chosen.name)
	}

	dest := filepath.Join(t.TempDir(), chosen.name)
	if _, err := saveTransfer(t.Context(), chosen, dest, renameOnExisting, newProgress(&out, "", chosen.size, false)); err != nil {
		t.Fatalf("saveTransfer: %v", err)
	}
	assertFileContent(t, dest, "pdf-bytes")
}

func TestBrowseDownloadGoesUpAndPicksRootFile(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	// Open Photos, go back up, then pick notes.txt, which is now item 2.
	chosen, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("1\n..\n2\n"), &out))
	if err != nil {
		t.Fatalf("browseDownload: %v", err)
	}
	if chosen.name != "notes.txt" {
		t.Errorf("browseDownload chose %q, want notes.txt", chosen.name)
	}
}

func TestBrowseDownloadMenuListsFoldersFirstWithSizes(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	if _, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("2\n"), &out)); err != nil {
		t.Fatalf("browseDownload: %v", err)
	}
	for _, want := range []string{"Browsing /", "1. Photos/", "2. notes.txt  (11 B)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("menu output missing %q:\n%s", want, out.String())
		}
	}
}

func TestBrowseDownloadQuitCancels(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	_, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("q\n"), &out))
	if !errors.Is(err, errDownloadCancelled) {
		t.Fatalf("browseDownload error = %v, want errDownloadCancelled", err)
	}
}

func TestBrowseDownloadInvalidAnswersAreAskedAgain(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	chosen, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("9\nx\n2\n"), &out))
	if err != nil {
		t.Fatalf("browseDownload: %v", err)
	}
	if chosen.name != "notes.txt" {
		t.Errorf("browseDownload chose %q, want notes.txt", chosen.name)
	}
	if !strings.Contains(out.String(), "enter a number from the list") {
		t.Errorf("output = %q, want a message for the invalid answers", out.String())
	}
}

func TestBrowseDownloadEndOfInputStops(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	_, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader(""), &out))
	if !errors.Is(err, errInputEnded) {
		t.Fatalf("browseDownload error = %v, want errInputEnded", err)
	}
}

func TestDownloadWithoutPathNeedsTerminal(t *testing.T) {
	srv := newBrowseServer(t)
	t.Chdir(t.TempDir())

	// runCLI gives the command non-terminal stdin, so the browser can't run.
	_, err := runCLI(t, srv.URL, "download")
	if err == nil || !strings.Contains(err.Error(), "needs a terminal") {
		t.Fatalf("download error = %v, want a message that the browser needs a terminal", err)
	}
	if _, statErr := os.Stat("notes.txt"); statErr == nil {
		t.Error("a file was downloaded without a chosen path")
	}
}

func TestFormatSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		n    int64
		want string
	}{
		{n: 0, want: "0 B"},
		{n: 1023, want: "1023 B"},
		{n: 1024, want: "1.0 KB"},
		{n: 1536, want: "1.5 KB"},
		{n: 5 << 20, want: "5.0 MB"},
		{n: 3 << 30, want: "3.0 GB"},
	}
	for _, tt := range tests {
		if got := formatSize(tt.n); got != tt.want {
			t.Errorf("formatSize(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestBrowseDownloadDotChoosesCurrentFolderAsZip(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	// 1 opens Photos, 1 opens 2026, '.' chooses that folder.
	chosen, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("1\n1\n.\n"), &out))
	if err != nil {
		t.Fatalf("browseDownload: %v", err)
	}
	if chosen.name != "2026.zip" {
		t.Errorf("browseDownload chose %q, want 2026.zip", chosen.name)
	}
	if !strings.Contains(out.String(), "'.' to download this folder as a zip") {
		t.Errorf("menu inside a folder doesn't mention the '.' key:\n%s", out.String())
	}
}

func TestBrowseDownloadDotAtRootIsRefusedThenNavigationWorks(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	// '.' at the root is refused, then 2 picks notes.txt.
	chosen, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader(".\n2\n"), &out))
	if err != nil {
		t.Fatalf("browseDownload: %v", err)
	}
	if chosen.name != "notes.txt" {
		t.Errorf("browseDownload chose %q, want notes.txt", chosen.name)
	}
	if !strings.Contains(out.String(), "the root folder can't be downloaded") {
		t.Errorf("output = %q, want a refusal for the root", out.String())
	}
}

func TestBrowseDownloadGoUpThenDotChoosesParent(t *testing.T) {
	t.Parallel()
	srv := newBrowseServer(t)
	var out bytes.Buffer

	// Open Photos, open 2026, go back up with '..', then '.' chooses Photos.
	chosen, err := browseDownload(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("1\n1\n..\n.\n"), &out))
	if err != nil {
		t.Fatalf("browseDownload: %v", err)
	}
	if chosen.name != "Photos.zip" {
		t.Errorf("browseDownload chose %q, want Photos.zip", chosen.name)
	}
}
