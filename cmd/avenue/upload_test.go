package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeAvenue implements the chunked upload endpoints the SDK calls. It records
// what it received so tests can check it.
type fakeAvenue struct {
	mu       sync.Mutex
	name     string
	parent   *string
	auth     string
	content  []byte
	rejectAs int // when non-zero, every request gets this status
}

func (f *fakeAvenue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.auth = r.Header.Get("Authorization")
	if f.rejectAs != 0 {
		w.WriteHeader(f.rejectAs)
		_, _ = w.Write([]byte(`{"message":"rejected"}`))
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/upload":
		var req struct {
			Name   string `json:"name"`
			Parent string `json:"parent"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.name = req.Name
		if req.Parent != "" {
			f.parent = &req.Parent
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"uploadId":"up-1","bytesReceived":0}`))

	case r.Method == http.MethodPut && r.URL.Path == "/v1/upload/up-1/chunk":
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var start, end, total int64
		if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.content = append(f.content, body...)
		_, _ = fmt.Fprintf(w, `{"uploadId":"up-1","bytesReceived":%d}`, end+1)

	case r.Method == http.MethodPost && r.URL.Path == "/v1/upload/up-1/complete":
		_, _ = fmt.Fprintf(w, `{"id":1,"uuid":"file-1","name":%q}`, f.name)

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// runCLI runs the root command with args against server, after saving a
// session for it. It returns the command's stdout and error.
func runCLI(t *testing.T, server string, args ...string) (string, error) {
	t.Helper()
	isolateConfigDir(t)
	if err := saveConfig(config{Server: server, Email: "a@example.com", SessionID: "abc"}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	// Empty stdin keeps the folder browser off, so uploads go to the root
	// folder unless a test passes --folder.
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestUploadSendsFileToRoot(t *testing.T) {
	const content = "hello avenue"
	fake := &fakeAvenue{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	path := filepath.Join(t.TempDir(), "hello.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	out, err := runCLI(t, srv.URL, "upload", path)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	if fake.name != "hello.txt" {
		t.Errorf("uploaded name = %q, want base name %q", fake.name, "hello.txt")
	}
	if fake.parent != nil {
		t.Errorf("parent = %q, want omitted for the root folder", *fake.parent)
	}
	if string(fake.content) != content {
		t.Errorf("uploaded bytes = %q, want %q", fake.content, content)
	}
	if fake.auth != "Token abc" {
		t.Errorf("Authorization = %q, want %q", fake.auth, "Token abc")
	}
	if want := "uploaded hello.txt (file-1)\n"; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestUploadContinuesPastBadFileAndReportsFailure(t *testing.T) {
	fake := &fakeAvenue{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	good := filepath.Join(dir, "good.txt")
	if err := os.WriteFile(good, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	// A directory is not a regular file, so it must fail without stopping
	// the upload of the file after it.
	_, err := runCLI(t, srv.URL, "upload", dir, good)
	if err == nil || !strings.Contains(err.Error(), "1 of 2 files failed") {
		t.Fatalf("upload error = %v, want '1 of 2 files failed'", err)
	}
	if fake.name != "good.txt" {
		t.Errorf("uploaded name = %q, want %q after the bad path", fake.name, "good.txt")
	}
}

func TestUploadStopsWhenSessionRejected(t *testing.T) {
	fake := &fakeAvenue{rejectAs: http.StatusUnauthorized}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
	}

	_, err := runCLI(t, srv.URL, "upload", a, b)
	if !errors.Is(err, errSessionExpired) {
		t.Fatalf("upload error = %v, want errSessionExpired", err)
	}
}

func TestUploadRequiresLogin(t *testing.T) {
	isolateConfigDir(t)

	cmd := newRootCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"upload", "whatever.txt"})
	if err := cmd.Execute(); !errors.Is(err, errNotLoggedIn) {
		t.Fatalf("upload error = %v, want errNotLoggedIn", err)
	}
}

func TestUploadMultipleFilesInOneCommand(t *testing.T) {
	fake := &fakeAvenue{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		paths = append(paths, p)
	}

	out, err := runCLI(t, srv.URL, append([]string{"upload"}, paths...)...)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if !strings.Contains(out, "uploaded "+name+" ") {
			t.Errorf("stdout = %q, want an uploaded line for %s", out, name)
		}
	}
}
