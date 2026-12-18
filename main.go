// Command avenue-cli is a command-line client for the Avenue file service.
package main

import (
	"os"

	"github.com/spf13/cobra"
)

func main() {
	// Cobra prints the error itself, so exiting here only sets the status.
	if err := newRootCmd().Execute(); err != nil {
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:          "avenue-cli",
		Short:        "Command-line client for Avenue file storage",
		SilenceUsage: true,
	}
	root.AddCommand(newLoginCmd(), newLogoutCmd(), newConfigCmd(), newUploadCmd(), newDownloadCmd())
	return root
}
