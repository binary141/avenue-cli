package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// loginServer accepts any login and returns a fixed session ID. It records the
// email and password it was sent.
func loginServer(t *testing.T) (*httptest.Server, *loginRecord) {
	t.Helper()
	rec := &loginRecord{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/login" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		rec.email, rec.password = req.Email, req.Password
		_, _ = w.Write([]byte(`{"session_id":"sess-1"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

type loginRecord struct {
	email    string
	password string
}

// runLoginCLI runs `login` with input on stdin, returning stdout, stderr and the
// command error.
func runLoginCLI(t *testing.T, input string, args ...string) (string, string, error) {
	t.Helper()
	isolateConfigDir(t)

	var stdout, stderr bytes.Buffer
	cmd := newRootCmd()
	cmd.SetIn(strings.NewReader(input))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(append([]string{"login"}, args...))
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err
}

func TestLoginPromptsForServerEmailAndPassword(t *testing.T) {
	srv, rec := loginServer(t)
	const password = "hunter22-secret"

	stdout, stderr, err := runLoginCLI(t, srv.URL+"\nuser@example.com\n"+password+"\n")
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	for _, prompt := range []string{"Enter server URL: ", "Enter email: ", "Enter password: "} {
		if !strings.Contains(stderr, prompt) {
			t.Errorf("stderr = %q, want it to contain prompt %q", stderr, prompt)
		}
	}
	if strings.Contains(stdout+stderr, password) {
		t.Errorf("password was printed to output: stdout=%q stderr=%q", stdout, stderr)
	}
	if rec.email != "user@example.com" || rec.password != password {
		t.Errorf("server got email %q password %q, want the entered values", rec.email, rec.password)
	}

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Server != srv.URL || cfg.Email != "user@example.com" || cfg.SessionID != "sess-1" {
		t.Errorf("saved config = %+v, want server, email and session from the login", cfg)
	}
	if strings.Contains(string(mustReadConfig(t)), password) {
		t.Error("saved config contains the password")
	}
}

func TestLoginRepromptsInvalidServerURL(t *testing.T) {
	srv, _ := loginServer(t)

	_, stderr, err := runLoginCLI(t, "ftp://avenue.example.com\n"+srv.URL+"\nuser@example.com\npass-1234\n")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.Contains(stderr, "must be an http or https URL") {
		t.Errorf("stderr = %q, want the rejection shown before the reprompt", stderr)
	}
	if n := strings.Count(stderr, "Enter server URL: "); n != 2 {
		t.Errorf("server URL prompt shown %d times, want 2", n)
	}
}

func TestLoginRepromptsEmptyEmailAndPassword(t *testing.T) {
	srv, _ := loginServer(t)

	_, stderr, err := runLoginCLI(t, srv.URL+"\n\nuser@example.com\n\npass-1234\n")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.Contains(stderr, "email is required") || !strings.Contains(stderr, "password is required") {
		t.Errorf("stderr = %q, want required-field messages for empty answers", stderr)
	}
}

func TestLoginBareHostUsesHTTPSUnlessHTTPFlag(t *testing.T) {
	// The test server speaks plain http, so a bare host that resolves to https
	// must fail, and the same host with --http must succeed.
	srv, _ := loginServer(t)
	bare := strings.TrimPrefix(srv.URL, "http://")

	if _, _, err := runLoginCLI(t, "user@example.com\npass-1234\n", "--server", bare); err == nil {
		t.Fatal("login with a bare host succeeded against an http server, want an https failure")
	}
	if _, err := loadConfig(); !errors.Is(err, errNotLoggedIn) {
		t.Errorf("config saved after failed https login: %v", err)
	}

	if _, _, err := runLoginCLI(t, "user@example.com\npass-1234\n", "--server", bare, "--http"); err != nil {
		t.Fatalf("login with --http: %v", err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Server != srv.URL {
		t.Errorf("saved server = %q, want %q", cfg.Server, srv.URL)
	}
}

func TestLoginFailsWhenInputEnds(t *testing.T) {
	// Input ends at the first prompt. Each prompt must return instead of
	// looping on the closed input.
	_, _, err := runLoginCLI(t, "")
	if !errors.Is(err, errInputEnded) {
		t.Fatalf("login error = %v, want errInputEnded", err)
	}
}

func TestLoginFlagsSkipPrompts(t *testing.T) {
	srv, rec := loginServer(t)

	_, stderr, err := runLoginCLI(t, "pass-1234\n", "--server", srv.URL, "--email", "flag@example.com")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if strings.Contains(stderr, "Enter server URL") || strings.Contains(stderr, "Enter email") {
		t.Errorf("stderr = %q, want no prompts for values given as flags", stderr)
	}
	if !strings.Contains(stderr, "Enter password: ") {
		t.Errorf("stderr = %q, want the password prompt", stderr)
	}
	if rec.email != "flag@example.com" {
		t.Errorf("server got email %q, want the flag value", rec.email)
	}
}

func TestLoginFailedSignInDoesNotSave(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	_, _, err := runLoginCLI(t, srv.URL+"\nuser@example.com\nwrong-pass\n")
	if err == nil || !strings.Contains(err.Error(), "sign-in failed") {
		t.Fatalf("login error = %v, want sign-in failed", err)
	}
	if _, err := loadConfig(); !errors.Is(err, errNotLoggedIn) {
		t.Errorf("loadConfig after failed login = %v, want errNotLoggedIn", err)
	}
}

// mustReadConfig returns the raw saved config file so tests can inspect it.
func mustReadConfig(t *testing.T) []byte {
	t.Helper()
	path, err := configPath()
	if err != nil {
		t.Fatalf("configPath: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	return b
}
