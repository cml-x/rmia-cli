package cli

import (
	"fmt"
	"sync"

	"github.com/spf13/cobra"
)

// topCommands build the commands of rmia, in the order the help lists them.
func topCommands() []func(Deps) *cobra.Command {
	return []func(Deps) *cobra.Command{
		newLoginCommand,
		newLogoutCommand,
		newWhoamiCommand,
		newRemoteCommand,
		newCLIAddonCommand,
		newSetBUCommand,
		newBUCommand,
		newSetEnvCommand,
		newClusterCommand,
		newTargetCommand,
		newEnvCommand,
		newServiceCommand,
		newLinkCommand,
		newPolicyCommand,
		newLogCommand,
		newCapacityCommand,
		newProjectCommand,
		newSchemaCommand,
		newRouteCommand,
		newAppCommand,
		newIntegrationCommand,
		newBuildCommand,
		newGroupCommand,
		newAPICommand,
		newStreamCommand,
		newAICommand,
		newTraceCommand,
		newSecretCommand,
		newConfigCommand,
		newMCPCommand,
		newVersionCommand,
	}
}

var (
	topNamed  sync.Once
	topByName []string
)

// topNames are the names of topCommands, read once from commands built for nobody.
func topNames() []string {
	topNamed.Do(func() {
		for _, build := range topCommands() {
			topByName = append(topByName, build(Deps{}).Name())
		}
	})
	return topByName
}

func NewRootCommand(d Deps) *cobra.Command { return rootOf(d, "") }

// rootOf builds rmia with every command, or with the one named only: a tool call of the MCP
// server runs one command, and has no use for the others.
func rootOf(d Deps, only string) *cobra.Command {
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
On an existing Kubernetes cluster, rmia cluster create --kubeconfig <file> is enough; on bare
servers, rmia remote cluster init comes first.`,
		Example: `  rmia login
  rmia set-bu payments
  rmia cluster create --name existing-1 --kubeconfig ~/.kube/config
  rmia remote cluster init --host 203.0.113.10 --user ubuntu
  rmia cluster create --name paris-1 --kubeconfig ~/.rmia/clusters/203.0.113.10.yaml`,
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
	for i, build := range topCommands() {
		if only == "" || topNames()[i] == only {
			root.AddCommand(build(d))
		}
	}
	withUsage(root)
	if only == "" {
		addAddonCommands(root, d)
	}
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
// notConfirmed refuses a deletion whose confirmation is not given: --yes=false is not one.
func notConfirmed(what string) error {
	return fmt.Errorf("deleting %s cannot be undone and is not confirmed: --yes (yes: true for an agent) stands for the confirmation of the user", what)
}

func requireFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		cmd.Flags().Lookup(name).Usage += " (required)"
		_ = cmd.MarkFlagRequired(name)
	}
}
