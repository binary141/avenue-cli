package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/binary141/avenue-cli/logger"
	"github.com/binary141/avenue/sdk"
)

func newLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "End the saved session and forget it locally",
		Args:  cobra.NoArgs,
		RunE:  runLogout,
	}
}

func runLogout(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig()
	if errors.Is(err, errNotLoggedIn) {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Not signed in.")
		return nil
	}
	if err != nil {
		return err
	}

	// The local session is removed even if the server call fails, so the
	// user is signed out on this machine either way. A failure is reported
	// as a warning because the server may still hold the session until it
	// expires.
	if _, err := sdk.NewClient(cfg.Server).Logout(authHeader(cfg.SessionID)); err != nil {
		logger.Warnf("server did not end session for '%s': %v", cfg.Server, err)
	}
	// Only the session is cleared, so settings such as the download directory
	// survive signing out.
	cfg.Email = ""
	cfg.SessionID = ""
	if err := saveConfig(cfg); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Signed out.")
	return nil
}
