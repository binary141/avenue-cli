package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// isolateConfigDir points the user config directory at a temp dir. Tests that
// call it set environment variables, so they must not run in parallel.
func isolateConfigDir(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
}

func TestLoadConfigMissingIsNotLoggedIn(t *testing.T) {
	isolateConfigDir(t)

	if _, err := loadConfig(); !errors.Is(err, errNotLoggedIn) {
		t.Fatalf("loadConfig() error = %v, want errNotLoggedIn", err)
	}
}

func TestSaveAndLoadConfigRoundTrip(t *testing.T) {
	isolateConfigDir(t)

	want := config{Server: "https://avenue.example.com", Email: "a@example.com", SessionID: "sess-1"}
	if err := saveConfig(want); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	got, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if got != want {
		t.Errorf("loadConfig() = %+v, want %+v", got, want)
	}

	path, err := configPath()
	if err != nil {
		t.Fatalf("configPath: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if perm := info.Mode().Perm(); perm != configFileMode {
		t.Errorf("config permissions = %o, want %o", perm, configFileMode)
	}
}

func TestLoadConfigWithoutSessionIsNotLoggedIn(t *testing.T) {
	isolateConfigDir(t)

	if err := saveConfig(config{Server: "https://avenue.example.com"}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	if _, err := loadConfig(); !errors.Is(err, errNotLoggedIn) {
		t.Fatalf("loadConfig() error = %v, want errNotLoggedIn", err)
	}
}

func TestDeleteConfigIsIdempotent(t *testing.T) {
	isolateConfigDir(t)

	if err := saveConfig(config{Server: "https://avenue.example.com", SessionID: "s"}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	for i := range 2 {
		if err := deleteConfig(); err != nil {
			t.Fatalf("deleteConfig call %d: %v", i+1, err)
		}
	}
	if _, err := loadConfig(); !errors.Is(err, errNotLoggedIn) {
		t.Fatalf("after delete, loadConfig() error = %v, want errNotLoggedIn", err)
	}
}
