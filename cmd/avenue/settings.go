package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

// settingDownloadDir is the setting for the directory downloads are saved to
// when --output is not given.
const settingDownloadDir = "download-dir"

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "View and change settings",
		Long: `View and change settings. They are kept with the saved session, and they
don't need a session to change.

  download-dir  the directory downloads are saved to when --output is not given.
                Unset, or set to "", means the current directory.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newConfigGetCmd(), newConfigSetCmd())
	return cmd
}

func newConfigGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <setting>",
		Short: "Print the value of a setting, or an empty line when it is unset",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			value, err := settingValue(cfg, args[0])
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), value)
			return nil
		},
	}
}

func newConfigSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <setting> <value>",
		Short: "Change a setting; an empty value unsets it",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			key, value := args[0], args[1]
			switch key {
			case settingDownloadDir:
				dir, err := checkDownloadDir(value)
				if err != nil {
					return err
				}
				cfg.DownloadDir = dir
			default:
				return unknownSetting(key)
			}
			if err := saveConfig(cfg); err != nil {
				return err
			}
			if value == "" {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s unset: downloads go to the current directory\n", key)
				return nil
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s set to %s\n", key, cfg.DownloadDir)
			return nil
		},
	}
}

// settingValue returns the saved value of the named setting, or "" when it is
// unset.
func settingValue(cfg config, key string) (string, error) {
	switch key {
	case settingDownloadDir:
		return cfg.DownloadDir, nil
	default:
		return "", unknownSetting(key)
	}
}

func unknownSetting(key string) error {
	return fmt.Errorf("unknown setting '%s': the settings are %s", key, settingDownloadDir)
}

// checkDownloadDir returns the absolute form of dir, which must be an existing
// directory. The absolute path is stored, so a later change of working
// directory doesn't move downloads. An empty dir is returned as is, meaning the
// current directory.
func checkDownloadDir(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("unable to resolve download directory '%s': %w", dir, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("download directory '%s' is not usable: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("download directory '%s' is not a directory", abs)
	}
	return abs, nil
}
