package cli

import (
	"fmt"
	"net/http"
	"os"
	"sort"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/kubeconfig"
	"github.com/cml-x/rmia-cli/internal/platform"
)

type createClusterFlags struct {
	owner                                ownerFlags
	name, kubeconfigFile, endpoint       string
	alias, description, provider, region string
}

func newClusterCreateCommand(d Deps) *cobra.Command {
	var f createClusterFlags
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Register a k3s cluster for a business unit or a whole organization",
		Long: `Registers a cluster with the platform, which joins it from the hub.

The cluster is given by its kubeconfig (--kubeconfig), read on this machine. For a Kubernetes you already run, any distribution, give its kubeconfig. From bare
servers, install k3s first with rmia remote cluster init (and rmia remote server add for more
machines), then give the kubeconfig it wrote, ~/.rmia/clusters/<host>.yaml.

By default the cluster belongs to the business unit chosen with rmia set-bu, or to the one of
--business-unit. With --org it belongs to the organization, and every business unit of it can
use it. The platform sets the labels after checking your rights; you cannot register a cluster
shared by every organization.

Needs:    rmia login; a business unit (rmia set-bu, --business-unit) or --org; the kubeconfig of
          the cluster; --endpoint when it names a loopback address.
Writes:   the cluster and its public keys in the platform, which then installs on it what
          environments need: Flux, Envoy Gateway, the CRDs of Camel K, the operators of the
          configurations and of the logs.
Prints:   the cluster, its endpoint, its status, its labels and the state of its base.
Next:     rmia cluster status <name>, until the base is ready.`,
		Example: `  rmia cluster create --name paris-1 --kubeconfig ~/.rmia/clusters/203.0.113.10.yaml --alias "Paris 1"
  rmia cluster create --name shared-1 --kubeconfig shared.yaml --org 298765432109876543`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			org, businessUnit, err := f.owner.resolve(d.Context)
			if err != nil {
				return err
			}
			raw, err := os.ReadFile(f.kubeconfigFile)
			if err != nil {
				return err
			}
			ready, err := kubeconfig.ForPlatform(raw, f.name, f.endpoint)
			if err != nil {
				return err
			}
			registry, err := d.Clusters()
			if err != nil {
				return err
			}
			cluster, err := registry.RegisterCluster(cmd.Context(), platform.ClusterRequest{
				Name:         f.name,
				Alias:        f.alias,
				Description:  f.description,
				KubeConfig:   string(ready),
				Org:          org,
				BusinessUnit: businessUnit,
				Provider:     f.provider,
				Region:       f.region,
			})
			if err != nil {
				return err
			}
			printCluster(cmd, cluster)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.name, "name", "", "name of the cluster in the platform")
	fl.StringVar(&f.kubeconfigFile, "kubeconfig", "", "kubeconfig of the cluster, such as the one rmia remote cluster init wrote")
	fl.StringVar(&f.endpoint, "endpoint", "", "public address of the API server, when the kubeconfig names a loopback address")
	fl.StringVar(&f.alias, "alias", "", "name shown in the console")
	fl.StringVar(&f.description, "description", "", "what the cluster is for")
	fl.StringVar(&f.provider, "provider", "", "who hosts the cluster")
	fl.StringVar(&f.region, "region", "", "where the cluster runs")
	requireFlags(cmd, "name", "kubeconfig")
	f.owner.bind(cmd, "the cluster serves")
	return cmd
}

func printCluster(cmd *cobra.Command, c platform.Cluster) {
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "Cluster %s registered\n", c.Name)
	if c.APIServerURL != "" {
		fmt.Fprintf(w, "  endpoint  %s\n", c.APIServerURL)
	}
	if c.Status != "" {
		fmt.Fprintf(w, "  status    %s\n", c.Status)
	}
	if c.Connection != "" {
		fmt.Fprintf(w, "  connection %s\n", connectionText(c.Connection))
	}
	keys := make([]string, 0, len(c.Labels))
	for k := range c.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(w, "  label     %s=%s\n", k, c.Labels[k])
	}
	if c.Base != nil {
		c.Base.VaultAccess = c.VaultAccess
		printBase(w, c.Name, *c.Base)
	}
}

func newClusterDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a cluster from the platform",
		Long: `Removes a cluster from the platform, which stops joining it from the hub. Nothing is removed on
the servers: k3s and what runs on it stay. Its environments can no
longer read their configurations. Refused while targets are placed on the cluster: delete them
first (rmia target delete). --yes stands for the confirmation.

Needs:    rmia login; rmia set-bu or --business-unit; the right to delete the cluster.
Writes:   removes the cluster from the platform; nothing on the servers.
Prints:   that the cluster is deleted, or why the platform refused.
Again:    a cluster already deleted is not found.`,
		Example: `  rmia cluster delete paris-1 --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return fmt.Errorf("deleting %s cannot be undone: the platform no longer reaches it, and its targets stop working. Add --yes to delete it", args[0])
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/clusters/%s", args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Cluster %s deleted\n", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	s.bindBusinessUnit(cmd)
	return cmd
}
