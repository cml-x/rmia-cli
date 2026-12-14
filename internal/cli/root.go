package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func NewRootCommand(d Deps) *cobra.Command {
	root := &cobra.Command{
		Use:   "rmia",
		Short: "Install k3s on your servers and register the cluster with RMIA Platform",
		Long: `rmia does from the command line what the console does, through the same API, so that what it
creates shows in the console: clusters, targets, environments, their services, private links,
network policies and logs. It also installs k3s on your servers over SSH and your side of a
private link. It acts in your organization, in the business unit of rmia set-bu and in the
environment of rmia set-env; --business-unit and --env change them for one command.

Every list and status command takes -o json, which gives the answer of the platform as it is.

Start with rmia config init --region <region> (the install script runs it), then rmia login.
On an existing Kubernetes cluster, rmia create cluster --kubeconfig <file> is enough; on bare
servers, rmia install k3s comes first.`,
		Example: `  rmia login
  rmia set-bu payments
  rmia create cluster --name existing-1 --kubeconfig ~/.kube/config
  rmia install k3s --host 203.0.113.10 --user ubuntu
  rmia create cluster --name paris-1 --host 203.0.113.10 --user ubuntu`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       d.Version,
		// rmia alone greets a person with the banner, then the help.
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprint(cmd.OutOrStdout(), bannerFor(d))
			_ = cmd.Help()
		},
	}
	if b := bannerFor(d); b != "" {
		root.SetVersionTemplate(b)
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
		newBUCommand(d),
		newSetEnvCommand(d),
		newClusterCommand(d),
		newTargetCommand(d),
		newEnvCommand(d),
		newServiceCommand(d),
		newLinkCommand(d),
		newPolicyCommand(d),
		newLogCommand(d),
		newCapacityCommand(d),
		newProjectCommand(d),
		newRouteCommand(d),
		newAppCommand(d),
		newIntegrationCommand(d),
		newGroupCommand(d),
		newAPICommand(d),
		newStreamCommand(d),
		newSecretCommand(d),
		newConfigCommand(d),
		newMCPCommand(d),
		newVersionCommand(d),
	)
	withUsage(root)
	return root
}

func newVersionCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Print the version of rmia",
		Long:    "Prints the version of rmia, the same as rmia --version.",
		Example: "  rmia version",
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), d.Version)
		},
	}
}

// requireFlags marks flags as required, and says so in their help.
func requireFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		cmd.Flags().Lookup(name).Usage += " (required)"
		_ = cmd.MarkFlagRequired(name)
	}
}
