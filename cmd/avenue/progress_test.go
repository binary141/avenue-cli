package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/binary141/avenue/sdk"
)

func TestProgressDrawsNothingWhenDisabled(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newProgress(&out, "demo", 100, false)

	p.set(50)
	_, _ = p.Write(make([]byte, 50))
	p.finish(true)
	if out.Len() != 0 {
		t.Errorf("disabled progress wrote %q, want nothing", out.String())
	}
}

func TestProgressRedrawsOnlyWhenPercentChanges(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newProgress(&out, "demo", 100, true)

	p.set(0)
	p.set(0)  // same percentage: no redraw
	p.set(50) // 50%
	p.set(51) // still 51%, so this draws
	p.set(51) // no redraw
	p.finish(true)

	want := "\rdemo   0%" + "\rdemo  50%" + "\rdemo  51%" + "\rdemo 100%\n"
	if out.String() != want {
		t.Errorf("progress output = %q, want %q", out.String(), want)
	}
}

func TestProgressCountsWrittenBytes(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newProgress(&out, "demo", 4, true)

	_, _ = p.Write([]byte("ab"))
	_, _ = p.Write([]byte("cd"))
	p.finish(true)

	if !strings.Contains(out.String(), "\rdemo  50%") || !strings.Contains(out.String(), "\rdemo 100%\n") {
		t.Errorf("progress output = %q, want 50%% then 100%%", out.String())
	}
}

func TestProgressClampsAndHandlesEmptyTransfers(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newProgress(&out, "empty", 0, true)

	p.set(0)
	p.finish(true)
	if want := "\rempty 100%\n"; out.String() != want {
		t.Errorf("empty transfer output = %q, want %q", out.String(), want)
	}

	var over bytes.Buffer
	q := newProgress(&over, "over", 10, true)
	q.set(25)
	if !strings.Contains(over.String(), "\rover 100%") || strings.Contains(over.String(), "250%") {
		t.Errorf("overshoot output = %q, want it clamped to 100%%", over.String())
	}
}

func TestProgressFailedFinishWithNothingDrawnWritesNothing(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	newProgress(&out, "demo", 100, true).finish(false)
	if out.Len() != 0 {
		t.Errorf("failed transfer with nothing drawn wrote %q, want nothing", out.String())
	}
}

func TestUploadInChunksReportsPercentage(t *testing.T) {
	srv, fake := newFolderServer(t)
	// Three chunks of uploadChunkSize. Percentages are truncated, so the steps are 33, 66 and 100.
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, make([]byte, 3*uploadChunkSize), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	var out bytes.Buffer
	uploaded, err := uploadFile(sdk.NewClient(srv.URL), authHeader("abc"), path, "", &out, true)
	if err != nil {
		t.Fatalf("uploadFile: %v", err)
	}
	if fake.name != "big.bin" || uploaded.UUID == "" {
		t.Errorf("uploaded name = %q, file %+v; want big.bin", fake.name, uploaded)
	}
	for _, want := range []string{"uploading big.bin", " 33%", " 66%", "100%\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("progress output missing %q: %q", want, out.String())
		}
	}
}

func TestDownloadReportsPercentage(t *testing.T) {
	srv, _ := newDownloadServer(t)
	dest := filepath.Join(t.TempDir(), "notes.txt")
	file := sdk.File{UUID: "f-notes", Name: "notes.txt", FileSize: int64(len("hello notes"))}

	var out bytes.Buffer
	if _, err := saveTransfer(t.Context(), fileTransfer(sdk.NewClient(srv.URL), authHeader("abc"), file), dest, renameOnExisting, newProgress(&out, "downloading notes.txt", file.FileSize, true)); err != nil {
		t.Fatalf("saveTransfer: %v", err)
	}
	assertFileContent(t, dest, "hello notes")
	if !strings.Contains(out.String(), "downloading notes.txt 100%") {
		t.Errorf("progress output = %q, want the download to reach 100%%", out.String())
	}
}
