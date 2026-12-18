package main

import (
	"bytes"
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

// folderTree serves the folder listing endpoint from an in-memory tree. Each
// response holds one folder, so reading a folder means following pages.
type folderTree struct {
	// children maps a parent folder UUID ("" for the root) to its subfolders,
	// already in name order.
	children map[string][]sdk.FolderItem
}

func (ft *folderTree) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	const pageLimit = 1
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	// Like the server, an empty type lists folders and files, and "folder" or
	// "file" lists only that kind.
	itemType := r.URL.Query().Get("type")
	var items []sdk.FolderItem
	for _, item := range ft.children[strings.TrimPrefix(r.URL.Path, "/v1/folder/list/")] {
		if itemType == "" || item.Type == itemType {
			items = append(items, item)
		}
	}
	start := (page - 1) * pageLimit
	var pageItems []sdk.FolderItem
	if start < len(items) {
		pageItems = items[start:min(start+pageLimit, len(items))]
	}
	if pageItems == nil {
		pageItems = []sdk.FolderItem{}
	}

	_ = json.NewEncoder(w).Encode(sdk.V1FolderContentsResponse{
		Items:       pageItems,
		BreadCrumbs: []sdk.Breadcrumb{},
		Page:        page,
		Limit:       pageLimit,
		Total:       len(items),
		Access:      "owner",
	})
}

// folder is a folder item with the fields the CLI reads.
func folder(uuid, name string) sdk.FolderItem {
	return sdk.FolderItem{Type: sdk.FolderItemTypeFolder, UUID: uuid, Name: name}
}

// newFolderServer serves a folder tree and the upload endpoints. The tree is:
//
//	/Photos/2026
//	/Photos/2025
//	/Receipts/Dup   (two folders named Dup, to test ambiguous paths)
//	/Receipts/Dup
func newFolderServer(t *testing.T) (*httptest.Server, *fakeAvenue) {
	t.Helper()
	fake := &fakeAvenue{}
	tree := &folderTree{children: map[string][]sdk.FolderItem{
		"":   {folder("p1", "Photos"), folder("p2", "Receipts")},
		"p1": {folder("p1a", "2025"), folder("p1b", "2026")},
		"p2": {folder("p2a", "Dup"), folder("p2b", "Dup")},
	}}

	mux := http.NewServeMux()
	mux.Handle("/v1/folder/list/", tree)
	mux.Handle("/", fake)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, fake
}

func TestListSubfoldersFollowsPages(t *testing.T) {
	t.Parallel()
	srv, _ := newFolderServer(t)
	c := sdk.NewClient(srv.URL)

	got, err := listItems(c, http.Header{}, "", sdk.FolderItemTypeFolder)
	if err != nil {
		t.Fatalf("listItems: %v", err)
	}
	if len(got) != 2 || got[0].Name != "Photos" || got[1].Name != "Receipts" {
		t.Errorf("root folders = %+v, want Photos and Receipts across two pages", got)
	}
}

func TestUploadWithFolderPathGoesIntoThatFolder(t *testing.T) {
	srv, fake := newFolderServer(t)
	path := writeTempFile(t, "report.txt", "data")

	if _, err := runCLI(t, srv.URL, "upload", "--folder", "Photos/2026", path); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if fake.parent == nil || *fake.parent != "p1b" {
		t.Errorf("parent = %v, want the UUID of Photos/2026 (p1b)", fake.parent)
	}
}

func TestUploadWithMissingFolderPathFails(t *testing.T) {
	srv, fake := newFolderServer(t)
	path := writeTempFile(t, "report.txt", "data")

	_, err := runCLI(t, srv.URL, "upload", "--folder", "Photos/2030", path)
	if err == nil || !strings.Contains(err.Error(), "no folder named '2030' in '/Photos'") {
		t.Fatalf("upload error = %v, want a missing-folder error", err)
	}
	if fake.name != "" {
		t.Error("a file was uploaded even though the folder does not exist")
	}
}

func TestUploadWithAmbiguousFolderPathFails(t *testing.T) {
	srv, fake := newFolderServer(t)
	path := writeTempFile(t, "report.txt", "data")

	_, err := runCLI(t, srv.URL, "upload", "--folder", "Receipts/Dup", path)
	if err == nil || !strings.Contains(err.Error(), "2 folders named 'Dup'") {
		t.Fatalf("upload error = %v, want an ambiguous-folder error", err)
	}
	if fake.name != "" {
		t.Error("a file was uploaded even though the path is ambiguous")
	}
}

func TestBrowseFolderChoices(t *testing.T) {
	t.Parallel()
	srv, _ := newFolderServer(t)
	c := sdk.NewClient(srv.URL)
	h := authHeader("abc")

	tests := []struct {
		name   string
		input  string
		want   string
		menuIn []string // substrings the menu output must contain
	}{
		{
			name:   "open a folder and select it with dot",
			input:  "1\n2\n.\n",
			want:   "p1b",
			menuIn: []string{"Upload into /", "1. Photos", "2. Receipts", "Upload into /Photos", "1. 2025", "2. 2026"},
		},
		{
			name:  "enter selects the current folder",
			input: "2\n\n",
			want:  "p2",
		},
		{
			name:  "go up from a subfolder",
			input: "1\n..\n2\n.\n",
			want:  "p2",
		},
		{
			name:  "going up at the root stays at the root",
			input: "..\n..\n.\n",
			want:  "",
		},
		{
			name:  "invalid answers are asked again",
			input: "x\n9\n0\n2\n.\n",
			want:  "p2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			got, err := browseFolder(c, h, newPrompter(strings.NewReader(tt.input), &out))
			if err != nil {
				t.Fatalf("browseFolder: %v", err)
			}
			if got != tt.want {
				t.Errorf("browseFolder chose %q, want %q", got, tt.want)
			}
			for _, s := range tt.menuIn {
				if !strings.Contains(out.String(), s) {
					t.Errorf("menu output missing %q:\n%s", s, out.String())
				}
			}
		})
	}
}

func TestBrowseFolderPromptSaysEnterUploads(t *testing.T) {
	t.Parallel()
	srv, _ := newFolderServer(t)
	var out bytes.Buffer

	if _, err := browseFolder(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader(".\n"), &out)); err != nil {
		t.Fatalf("browseFolder: %v", err)
	}
	if !strings.Contains(out.String(), "Press Enter to upload here") {
		t.Errorf("prompt output = %q, want it to say Enter uploads here", out.String())
	}
}

func TestBrowseFolderInvalidAnswerIsReported(t *testing.T) {
	t.Parallel()
	srv, _ := newFolderServer(t)
	var out bytes.Buffer

	_, err := browseFolder(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("9\n.\n"), &out))
	if err != nil {
		t.Fatalf("browseFolder: %v", err)
	}
	if !strings.Contains(out.String(), "enter a number from the list") {
		t.Errorf("output = %q, want a message about the invalid number", out.String())
	}
}

func TestBrowseFolderQuitCancelsUpload(t *testing.T) {
	t.Parallel()
	srv, _ := newFolderServer(t)
	var out bytes.Buffer

	_, err := browseFolder(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader("q\n"), &out))
	if !errors.Is(err, errUploadCancelled) {
		t.Fatalf("browseFolder error = %v, want errUploadCancelled", err)
	}
}

func TestBrowseFolderEndOfInputStops(t *testing.T) {
	t.Parallel()
	srv, _ := newFolderServer(t)
	var out bytes.Buffer

	_, err := browseFolder(sdk.NewClient(srv.URL), authHeader("abc"), newPrompter(strings.NewReader(""), &out))
	if !errors.Is(err, errInputEnded) {
		t.Fatalf("browseFolder error = %v, want errInputEnded", err)
	}
}

func TestBrowsedFolderIsUploadDestination(t *testing.T) {
	srv, fake := newFolderServer(t)
	c := sdk.NewClient(srv.URL)
	h := authHeader("abc")
	path := writeTempFile(t, "scan.pdf", "pdf bytes")

	var out bytes.Buffer
	parent, err := browseFolder(c, h, newPrompter(strings.NewReader("1\n1\n.\n"), &out))
	if err != nil {
		t.Fatalf("browseFolder: %v", err)
	}
	if _, err := uploadFile(c, h, path, parent, &out, false); err != nil {
		t.Fatalf("uploadFile: %v", err)
	}
	if fake.parent == nil || *fake.parent != "p1a" {
		t.Errorf("parent = %v, want the browsed folder p1a", fake.parent)
	}
	if fake.name != "scan.pdf" {
		t.Errorf("uploaded name = %q, want scan.pdf", fake.name)
	}
}

func TestChooseFolderWithoutTerminalUsesRoot(t *testing.T) {
	srv, fake := newFolderServer(t)
	path := writeTempFile(t, "root.txt", "x")

	// runCLI gives the command non-terminal stdin, so no folder is chosen.
	if _, err := runCLI(t, srv.URL, "upload", path); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if fake.parent != nil {
		t.Errorf("parent = %q, want the root folder (omitted)", *fake.parent)
	}
}

// writeTempFile writes content to a new file in a temp directory and returns its path.
func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	return path
}
