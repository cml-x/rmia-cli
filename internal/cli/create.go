package cli

import (
	"context"
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/k3s"
	"github.com/cml-x/rmia-cli/internal/kubeconfig"
	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/remote"
)

func newCreateCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Register resources with the platform",
	}
	cmd.AddCommand(newCreateClusterCommand(d))
	return cmd
}

type createClusterFlags struct {
	ssh                                  sshFlags
	owner                                ownerFlags
	name, kubeconfigFile, endpoint       string
	alias, description, provider, region string
}

func newCreateClusterCommand(d Deps) *cobra.Command {
	var f createClusterFlags
	cmd := &cobra.Command{
		Use:   "cluster",
		Short: "Register a k3s cluster for a business unit or a whole organization",
		Long: `Registers a cluster with the platform, which joins it from the hub.

By default the cluster belongs to the business unit chosen with rmia set-bu, or to the one of
--business-unit. With --org it belongs to the organization, and every business unit of it can
use it. The platform sets the labels after
checking your rights; you cannot register a cluster shared by every organization.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			org, businessUnit, err := f.owner.resolve(d.Context)
			if err != nil {
				return err
			}
			raw, endpoint, err := f.readKubeconfig(cmd.Context(), d)
			if err != nil {
				return err
			}
			ready, err := kubeconfig.ForPlatform(raw, f.name, endpoint)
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
	f.ssh.bind(fl)
	fl.StringVar(&f.name, "name", "", "name of the cluster in the platform")
	fl.StringVar(&f.kubeconfigFile, "kubeconfig", "", "kubeconfig of the cluster, instead of reading it over SSH")
	fl.StringVar(&f.endpoint, "endpoint", "", "public address of the API server (default the host)")
	fl.StringVar(&f.alias, "alias", "", "name shown in the console")
	fl.StringVar(&f.description, "description", "", "what the cluster is for")
	fl.StringVar(&f.provider, "provider", "", "who hosts the cluster")
	fl.StringVar(&f.region, "region", "", "where the cluster runs")
	_ = cmd.MarkFlagRequired("name")
	f.owner.bind(cmd, "the cluster serves")
	cmd.MarkFlagsOneRequired("kubeconfig", "host")
	cmd.MarkFlagsMutuallyExclusive("kubeconfig", "host")
	return cmd
}

// readKubeconfig reads the kubeconfig from the file given, or from the k3s of the host.
func (f *createClusterFlags) readKubeconfig(ctx context.Context, d Deps) ([]byte, string, error) {
	if f.kubeconfigFile != "" {
		raw, err := os.ReadFile(f.kubeconfigFile)
		return raw, f.endpoint, err
	}
	target, err := f.ssh.target()
	if err != nil {
		return nil, "", err
	}
	endpoint := f.endpoint
	if endpoint == "" {
		endpoint = target.Hostname()
	}
	session, err := d.Dialer.Dial(ctx, target)
	if err != nil {
		return nil, "", err
	}
	defer session.Close()
	root := remote.AsRoot(session, target.User)
	installed, err := remote.FileExists(ctx, root, k3s.KubeconfigPath)
	if err != nil {
		return nil, "", err
	}
	if !installed {
		return nil, "", fmt.Errorf("k3s is not installed on %s; install it first:\n  rmia install k3s --host %s --user %s",
			target.Host, target.Host, target.User)
	}
	raw, err := remote.ReadFile(ctx, root, k3s.KubeconfigPath)
	return raw, endpoint, err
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
	keys := make([]string, 0, len(c.Labels))
	for k := range c.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(w, "  label     %s=%s\n", k, c.Labels[k])
	}
}
