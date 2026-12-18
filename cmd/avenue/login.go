package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/binary141/avenue/sdk"
)

// loginTimeout bounds the sign-in request. Uploads have no overall timeout
// because a large file can legitimately take a long time.
const loginTimeout = 30 * time.Second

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
	p := newPrompter(cmd.InOrStdin(), cmd.ErrOrStderr())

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

	// Settings are kept across sign-in, so only the session fields are replaced.
	settings, err := readConfig()
	if err != nil {
		return err
	}
	if err := saveConfig(config{Server: baseURL, Email: email, SessionID: resp.SessionID, DownloadDir: settings.DownloadDir}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Signed in as %s to %s\n", email, baseURL)
	return nil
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
