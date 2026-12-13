package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func NewRootCommand(d Deps) *cobra.Command {
	root := &cobra.Command{
		Use:           "rmia",
		Short:         "Install k3s on your servers and register the cluster with RMIA Platform",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       d.Version,
	}
	root.SetOut(d.Out)
	root.SetErr(d.Err)
	root.AddCommand(
		newLoginCommand(d),
		newLogoutCommand(d),
		newWhoamiCommand(d),
		newInstallCommand(d),
		newCreateCommand(d),
		newAddCommand(d),
		newEnableCommand(d),
		newDisableCommand(d),
		newSetBUCommand(d),
		newConfigCommand(d),
		newVersionCommand(d),
	)
	return root
}

func newVersionCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version of rmia",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), d.Version)
		},
	}
}
