package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runSettingsCLI runs the CLI with args and returns its stdout and error. It
// doesn't reset the config directory, so a test can seed settings first.
func runSettingsCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestConfigSetDownloadDirStoresAbsolutePath(t *testing.T) {
	isolateConfigDir(t)
	base := t.TempDir()
	t.Chdir(base)
	if err := os.Mkdir("sub", 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	want, err := filepath.Abs("sub")
	if err != nil {
		t.Fatalf("abs: %v", err)
	}

	if _, err := runSettingsCLI(t, "config", "set", "download-dir", "sub"); err != nil {
		t.Fatalf("config set: %v", err)
	}
	cfg, err := readConfig()
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if cfg.DownloadDir != want {
		t.Errorf("DownloadDir = %q, want the absolute path %q", cfg.DownloadDir, want)
	}
}

func TestConfigSetDownloadDirRejectsMissingAndFiles(t *testing.T) {
	isolateConfigDir(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	tests := []struct {
		name string
		dir  string
		want string
	}{
		{name: "missing", dir: filepath.Join(dir, "nope"), want: "not usable"},
		{name: "a file", dir: file, want: "not a directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runSettingsCLI(t, "config", "set", "download-dir", tt.dir)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("config set error = %v, want %q", err, tt.want)
			}
		})
	}
	cfg, err := readConfig()
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if cfg.DownloadDir != "" {
		t.Errorf("a rejected value was saved: DownloadDir = %q", cfg.DownloadDir)
	}
}

func TestConfigEmptyValueUnsetsDownloadDir(t *testing.T) {
	isolateConfigDir(t)
	if err := saveConfig(config{DownloadDir: t.TempDir()}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	if _, err := runSettingsCLI(t, "config", "set", "download-dir", ""); err != nil {
		t.Fatalf("config set: %v", err)
	}
	out, err := runSettingsCLI(t, "config", "get", "download-dir")
	if err != nil {
		t.Fatalf("config get: %v", err)
	}
	if out != "\n" {
		t.Errorf("config get after unset printed %q, want an empty line", out)
	}
}

func TestConfigGetPrintsSetting(t *testing.T) {
	isolateConfigDir(t)
	dir := t.TempDir()
	if err := saveConfig(config{DownloadDir: dir}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	out, err := runSettingsCLI(t, "config", "get", "download-dir")
	if err != nil {
		t.Fatalf("config get: %v", err)
	}
	if out != dir+"\n" {
		t.Errorf("config get printed %q, want %q", out, dir+"\n")
	}
}

func TestConfigRejectsUnknownSetting(t *testing.T) {
	isolateConfigDir(t)

	for _, args := range [][]string{
		{"config", "get", "colour"},
		{"config", "set", "colour", "blue"},
	} {
		if _, err := runSettingsCLI(t, args...); err == nil || !strings.Contains(err.Error(), "unknown setting 'colour'") {
			t.Errorf("%v error = %v, want an unknown setting error", args, err)
		}
	}
}

func TestDownloadUsesConfiguredDirectory(t *testing.T) {
	srv, _ := newDownloadServer(t)
	isolateConfigDir(t)
	saved := t.TempDir()
	if err := saveConfig(config{Server: srv.URL, Email: "a@example.com", SessionID: "abc", DownloadDir: saved}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	cwd := t.TempDir()
	t.Chdir(cwd)

	if _, err := runSettingsCLI(t, "download", "notes.txt"); err != nil {
		t.Fatalf("download: %v", err)
	}
	assertFileContent(t, filepath.Join(saved, "notes.txt"), "hello notes")
	if _, err := os.Stat(filepath.Join(cwd, "notes.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file also saved to the current directory: %v", err)
	}
}

func TestDownloadOutputIgnoresConfiguredDirectory(t *testing.T) {
	srv, _ := newDownloadServer(t)
	isolateConfigDir(t)
	if err := saveConfig(config{Server: srv.URL, Email: "a@example.com", SessionID: "abc", DownloadDir: t.TempDir()}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "explicit.txt")

	if _, err := runSettingsCLI(t, "download", "notes.txt", "-o", dest); err != nil {
		t.Fatalf("download: %v", err)
	}
	assertFileContent(t, dest, "hello notes")
}

func TestLogoutKeepsSettings(t *testing.T) {
	isolateConfigDir(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	if err := saveConfig(config{Server: srv.URL, Email: "a@example.com", SessionID: "abc", DownloadDir: dir}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	if _, err := runSettingsCLI(t, "logout"); err != nil {
		t.Fatalf("logout: %v", err)
	}
	cfg, err := readConfig()
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if cfg.SessionID != "" || cfg.Email != "" {
		t.Errorf("session survived logout: %+v", cfg)
	}
	if cfg.DownloadDir != dir {
		t.Errorf("DownloadDir after logout = %q, want %q", cfg.DownloadDir, dir)
	}
}

func TestLoginKeepsSettings(t *testing.T) {
	srv, _ := loginServer(t)
	isolateConfigDir(t)
	dir := t.TempDir()
	if err := saveConfig(config{DownloadDir: dir}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	cmd := newRootCmd()
	cmd.SetIn(strings.NewReader("pass\n"))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"login", "--server", srv.URL, "--email", "user@example.com", "--http"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("login: %v", err)
	}

	cfg, err := readConfig()
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if cfg.SessionID == "" {
		t.Fatal("login saved no session")
	}
	if cfg.DownloadDir != dir {
		t.Errorf("DownloadDir after login = %q, want %q", cfg.DownloadDir, dir)
	}
}
