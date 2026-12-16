package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/platform"
)

// The addons are listed by the platform, not here: a new addon needs no new version of the CLI.
func newEnableCommand(d Deps) *cobra.Command {
	return newAddonCommand(d, true)
}

func newDisableCommand(d Deps) *cobra.Command {
	return newAddonCommand(d, false)
}

func newAddonCommand(d Deps, enabled bool) *cobra.Command {
	var owner ownerFlags
	var cluster string
	verb, short := "enable", "Turn on an addon of the platform for one of your clusters, such as otel"
	if !enabled {
		verb, short = "disable", "Turn off an addon of the platform for one of your clusters"
	}
	cmd := &cobra.Command{
		Use:   verb + " <addon>",
		Short: short,
		Long: short + `.

The platform sets up each addon once; this command only adds your cluster to it, or removes it.
The settings of the addon, such as where the telemetry goes, are given by the platform.

Needs:    rmia login; the cluster registered (rmia cluster create); a business unit (rmia set-bu,
          --business-unit) or --org, the one the cluster serves.
Writes:   the list of clusters of the addon in the platform; nothing on the cluster itself.
Prints:   the new state of the addon for the cluster, or that it already was in it.
Again:    safe.`,
		Example: "  rmia " + verb + " otel --cluster paris-1",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			org, businessUnit, err := owner.resolve(d.Context)
			if err != nil {
				return err
			}
			addons, err := d.Addons()
			if err != nil {
				return err
			}
			state, err := addons.SetClusterAddon(cmd.Context(), platform.AddonRequest{
				Addon:        args[0],
				Cluster:      cluster,
				Enabled:      enabled,
				Org:          org,
				BusinessUnit: businessUnit,
			})
			if err != nil {
				return err
			}
			printAddonState(cmd, state)
			return nil
		},
	}
	cmd.Flags().StringVar(&cluster, "cluster", "", "name of the cluster")
	requireFlags(cmd, "cluster")
	owner.bind(cmd, "a cluster that serves")
	return cmd
}

func printAddonState(cmd *cobra.Command, s platform.AddonState) {
	state := "off"
	if s.Enabled {
		state = "on"
	}
	if s.Changed {
		fmt.Fprintf(cmd.OutOrStdout(), "%s is now %s for %s\n", s.Addon, state, s.Cluster)
		return
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s was already %s for %s\n", s.Addon, state, s.Cluster)
}
