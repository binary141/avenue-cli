package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/binary141/avenue/sdk"
)

const (
	configDirName  = "avenue-cli"
	configFileName = "config.json"
	// The file holds a session token that grants access to the account, so
	// only the owner may read it.
	configDirMode  = 0o700
	configFileMode = 0o600
)

// errNotLoggedIn is returned when no saved session exists. Commands that need
// one should tell the user to run `login`.
var errNotLoggedIn = errors.New("not signed in: run 'avenue-cli login' first")

// config is the state the CLI saves: the session that `login` creates, plus
// settings. It holds the session token, never the password. DownloadDir is a
// setting, so `login` and `logout` keep it.
type config struct {
	Server    string `json:"server"`
	Email     string `json:"email"`
	SessionID string `json:"sessionId"`
	// DownloadDir is where downloads without --output are saved. Empty means
	// the current directory.
	DownloadDir string `json:"downloadDir,omitempty"`
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("unable to locate the user config directory: %w", err)
	}
	return filepath.Join(dir, configDirName, configFileName), nil
}

// readConfig returns the saved config, which is empty if none exists. It does
// not require a session, so settings can be read and changed while signed out.
func readConfig() (config, error) {
	path, err := configPath()
	if err != nil {
		return config{}, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return config{}, nil
	}
	if err != nil {
		return config{}, fmt.Errorf("unable to read config '%s': %w", path, err)
	}

	var cfg config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return config{}, fmt.Errorf("unable to parse config '%s': %w", path, err)
	}
	return cfg, nil
}

// loadConfig returns the saved config for commands that need a session.
func loadConfig() (config, error) {
	cfg, err := readConfig()
	if err != nil {
		return config{}, err
	}
	if cfg.Server == "" || cfg.SessionID == "" {
		return config{}, errNotLoggedIn
	}
	return cfg, nil
}

func saveConfig(cfg config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), configDirMode); err != nil {
		return fmt.Errorf("unable to create config directory for '%s': %w", path, err)
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("unable to encode config: %w", err)
	}
	if err := os.WriteFile(path, b, configFileMode); err != nil {
		return fmt.Errorf("unable to write config '%s': %w", path, err)
	}
	// WriteFile leaves the mode of an existing file alone, so set it again.
	if err := os.Chmod(path, configFileMode); err != nil {
		return fmt.Errorf("unable to restrict permissions on config '%s': %w", path, err)
	}
	return nil
}

// authHeader builds the header the server reads the mobile session from.
func authHeader(sessionID string) http.Header {
	return http.Header{"Authorization": []string{"Token " + sessionID}}
}

// isUnauthorized reports whether err is an API response of 401, meaning the
// saved session is no longer valid.
func isUnauthorized(err error) bool {
	var apiErr *sdk.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized
}
