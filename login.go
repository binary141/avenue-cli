package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/binary141/avenue/sdk"
)

// loginTimeout bounds the sign-in request. Uploads have no overall timeout
// because a large file can legitimately take a long time.
const loginTimeout = 30 * time.Second

// errInputEnded is returned when input ends before a prompt is answered. Prompts
// retry on bad answers, so without this a closed stdin would loop forever.
var errInputEnded = errors.New("input ended before a value was entered")

// Schemes a server URL can use.
const (
	schemeHTTPS = "https"
	schemeHTTP  = "http"
)

func newLoginCmd() *cobra.Command {
	var server, email string
	var useHTTP bool

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to an Avenue server and save the session",
		Long: `Sign in to an Avenue server. Any value not given as a flag is asked for at a
prompt: the server URL, the email and the password. On a terminal the password
is typed without echo. It is never saved. The session token is saved to the user
config directory with owner-only permissions.

A server URL without a scheme uses https. Pass --http to use http for such URLs
instead. A URL with an explicit http:// or https:// always uses that scheme.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			defaultScheme := schemeHTTPS
			if useHTTP {
				defaultScheme = schemeHTTP
			}
			return runLogin(cmd, server, email, defaultScheme)
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "Avenue server URL, e.g. avenue.example.com (prompted for when omitted)")
	cmd.Flags().StringVar(&email, "email", "", "account email (prompted for when omitted)")
	cmd.Flags().BoolVar(&useHTTP, "http", false, "use http instead of https for a server URL that has no scheme")
	return cmd
}

func runLogin(cmd *cobra.Command, server, email, defaultScheme string) error {
	p := prompter{in: bufio.NewReader(cmd.InOrStdin()), out: cmd.ErrOrStderr()}
	if f, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		p.tty = f
	}

	normalize := func(raw string) (string, error) {
		return normalizeServer(raw, defaultScheme)
	}
	var baseURL string
	var err error
	if server == "" {
		baseURL, err = ask(p.line, "Enter server URL: ", p.out, normalize)
	} else {
		baseURL, err = normalize(server)
	}
	if err != nil {
		return err
	}

	if email == "" {
		email, err = ask(p.line, "Enter email: ", p.out, requireValue("email"))
		if err != nil {
			return err
		}
	}
	password, err := ask(p.secret, "Enter password: ", p.out, requireValue("password"))
	if err != nil {
		return err
	}

	c := sdk.NewClient(baseURL)
	c.HTTPClient = &http.Client{Timeout: loginTimeout}
	resp, err := c.Login(http.Header{}, sdk.LoginRequest{Email: email, Password: password, ClientType: sdk.LoginClientTypeCLI})
	if err != nil {
		var apiErr *sdk.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized {
			return errors.New("sign-in failed: check the email and password")
		}
		return fmt.Errorf("unable to sign in to '%s': %w", baseURL, err)
	}
	if resp.SessionID == "" {
		return fmt.Errorf("server '%s' did not return a session", baseURL)
	}

	if err := saveConfig(config{Server: baseURL, Email: email, SessionID: resp.SessionID}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Signed in as %s to %s\n", email, baseURL)
	return nil
}

// prompter reads answers to login prompts. Prompts are written to out (stderr)
// so that stdout carries only results.
type prompter struct {
	in  *bufio.Reader
	out io.Writer
	// tty is set when stdin is a terminal. Secrets are then read without echo.
	tty *os.File
}

// line prompts and returns the answer with surrounding whitespace removed.
func (p prompter) line(prompt string) (string, error) {
	_, _ = fmt.Fprint(p.out, prompt)
	raw, err := p.readLine()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(raw), nil
}

// secret prompts for a value that must not be shown. On a terminal nothing is
// echoed. Piped input is read as-is, so the value is never printed either way.
func (p prompter) secret(prompt string) (string, error) {
	_, _ = fmt.Fprint(p.out, prompt)
	if p.tty != nil {
		b, err := term.ReadPassword(int(p.tty.Fd()))
		_, _ = fmt.Fprintln(p.out)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	raw, err := p.readLine()
	if err != nil {
		return "", err
	}
	return strings.TrimRight(raw, "\r\n"), nil
}

// readLine reads one line, including a final line without a newline. Input that
// ends before any byte arrives is errInputEnded.
func (p prompter) readLine() (string, error) {
	line, err := p.in.ReadString('\n')
	if errors.Is(err, io.EOF) && line == "" {
		return "", errInputEnded
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return line, nil
}

// ask calls read until validate accepts the answer, printing each rejection.
// It returns read's error as soon as one occurs, such as at end of input.
func ask(read func(prompt string) (string, error), prompt string, out io.Writer, validate func(string) (string, error)) (string, error) {
	for {
		answer, err := read(prompt)
		if err != nil {
			return "", err
		}
		value, err := validate(answer)
		if err == nil {
			return value, nil
		}
		_, _ = fmt.Fprintln(out, err)
	}
}

// requireValue accepts any non-empty answer.
func requireValue(name string) func(string) (string, error) {
	return func(v string) (string, error) {
		if v == "" {
			return "", fmt.Errorf("%s is required", name)
		}
		return v, nil
	}
}

// normalizeServer checks that raw is an http(s) URL with a host and returns it
// without a trailing slash, the form the SDK expects. A raw value with no
// "://" gets defaultScheme in front, so "avenue.example.com:8080" becomes
// "<defaultScheme>://avenue.example.com:8080".
func normalizeServer(raw, defaultScheme string) (string, error) {
	if raw == "" {
		return "", errors.New("server URL is required")
	}
	if !strings.Contains(raw, "://") {
		raw = defaultScheme + "://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid server URL '%s': %w", raw, err)
	}
	if (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS) || u.Host == "" {
		return "", fmt.Errorf("server URL '%s' must be an http or https URL with a host", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}
