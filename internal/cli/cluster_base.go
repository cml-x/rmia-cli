package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/platform"
)

// baseOf calls the API on the base of a cluster, for the business unit or the organization it serves.
func baseOf(ctx context.Context, d Deps, owner ownerFlags, method, cluster string) (platform.ClusterBase, error) {
	var base platform.ClusterBase
	org, businessUnit, err := owner.resolve(d.Context)
	if err != nil {
		return base, err
	}
	api, err := d.API()
	if err != nil {
		return base, err
	}
	path := "/cloud/v1/clusters/" + url.PathEscape(cluster) + "/base"
	if org != "" {
		path += "?org=" + url.QueryEscape(org)
	}
	var in any
	if method == http.MethodPost {
		in = struct{}{}
	}
	return base, api.Call(ctx, method, path, businessUnit, in, &base)
}

func newClusterStatusCommand(d Deps) *cobra.Command {
	var owner ownerFlags
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "status <name>",
		Short: "Tell whether a cluster has what it needs to run environments",
		Long: `Reads the base of a cluster: what the platform installs on it so that environments can run there
(Flux, Envoy Gateway, the CRDs of Camel K, the operators of the configurations and of the logs).
The state is ready, installing, failed with the reason, or none for a cluster registered before the platform installed a base.

Needs:    rmia login; the cluster registered (rmia cluster create); a business unit (rmia set-bu,
          --business-unit) or --org, the one the cluster serves.
Writes:   nothing.
Prints:   the state, the reason, and the state of each element; with -o json, the answer of the
          platform.
Next:     rmia cluster upgrade <name> when the state is none or failed.`,
		Example: `  rmia cluster status paris-1
  rmia cluster status paris-1 -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := baseOf(cmd.Context(), d, owner, http.MethodGet, args[0])
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, base, func() { printBase(w, args[0], base) })
		},
	}
	owner.bind(cmd, "a cluster that serves")
	out.bind(cmd)
	return cmd
}

func newClusterUpgradeCommand(d Deps) *cobra.Command {
	var owner ownerFlags
	cmd := &cobra.Command{
		Use:   "upgrade <name>",
		Short: "Install the base of a cluster, or bring it to the versions of the platform",
		Long: `Installs what a cluster needs to run environments, or brings it to the versions the platform now
gives. Only this cluster changes. rmia cluster create does it for a new cluster: use this command
for a cluster registered before, after an upgrade of the platform, or to try again after a failure.

Needs:    rmia login; the cluster registered (rmia cluster create); a business unit (rmia set-bu,
          --business-unit) or --org, the one the cluster serves.
Writes:   the base on the cluster: Flux, Envoy Gateway, the CRDs of Camel K, the operators
          of the configurations and of the logs.
Prints:   that the installation started; it goes on after the command ends.
Again:    safe; what is already at the right version stays as it is.
Next:     rmia cluster status <name>.`,
		Example: "  rmia cluster upgrade paris-1",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := baseOf(cmd.Context(), d, owner, http.MethodPost, args[0])
			if err != nil {
				return err
			}
			printBase(cmd.OutOrStdout(), args[0], base)
			return nil
		},
	}
	owner.bind(cmd, "a cluster that serves")
	return cmd
}

var baseSignals = map[string]string{"ready": "green", "installing": "orange", "waiting": "gray", "failed": "red"}

func printBase(w io.Writer, cluster string, base platform.ClusterBase) {
	fmt.Fprintf(w, "Base of %s: %s\n", cluster, mark(w, baseSignals[base.State], base.State))
	switch base.State {
	case "ready":
	case "none":
		fmt.Fprintf(w, "Install it with: rmia cluster upgrade %s\n", cluster)
	default:
		if base.Message != "" {
			fmt.Fprintf(w, "  %s\n", base.Message)
		}
	}
	if len(base.Elements) == 0 {
		return
	}
	names := make([]string, 0, len(base.Elements))
	for name := range base.Elements {
		names = append(names, name)
	}
	sort.Strings(names)
	tw := table(w)
	fmt.Fprintln(tw, "ELEMENT\tSTATE")
	for _, name := range names {
		fmt.Fprintf(tw, "%s\t%s\n", name, mark(w, baseSignals[base.Elements[name]], base.Elements[name]))
	}
	tw.Flush()
}
