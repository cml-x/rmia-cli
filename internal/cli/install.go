package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/k3s"
	"github.com/cml-x/rmia-cli/internal/kubeconfig"
	"github.com/cml-x/rmia-cli/internal/remote"
)

func newInstallCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install k3s, or your side of a private link, on your servers",
	}
	cmd.AddCommand(newInstallK3sCommand(d), newInstallPrivateLinkCommand(d))
	return cmd
}

type installK3sFlags struct {
	ssh                     sshFlags
	version, channel        string
	traefik, serviceLB      bool
	tlsSANs, nodeLabels     []string
	hubCIDRs                []string
	endpoint, kubeconfigOut string
	wait                    time.Duration
}

func newInstallK3sCommand(d Deps) *cobra.Command {
	var f installK3sFlags
	cmd := &cobra.Command{
		Use:   "k3s",
		Short: "Install a k3s server on a host over SSH, with the official k3s script",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := f.ssh.target()
			if err != nil {
				return err
			}
			endpoint := f.endpoint
			if endpoint == "" {
				endpoint = target.Hostname()
			}
			session, err := d.Dialer.Dial(cmd.Context(), target)
			if err != nil {
				return err
			}
			defer session.Close()

			installer := k3s.Installer{Runner: remote.AsRoot(session, target.User), Log: cmd.ErrOrStderr()}
			raw, err := installer.Install(cmd.Context(), k3s.InstallOptions{
				Version:  f.version,
				Channel:  f.channel,
				HubCIDRs: f.hubCIDRs,
				Wait:     f.wait,
				Server: k3s.ServerOptions{
					TLSSANs:    append([]string{endpoint}, f.tlsSANs...),
					Traefik:    f.traefik,
					ServiceLB:  f.serviceLB,
					NodeLabels: f.nodeLabels,
				},
			})
			if err != nil {
				return err
			}

			name := target.Hostname()
			ready, err := kubeconfig.ForPlatform(raw, name, endpoint)
			if err != nil {
				return err
			}
			out := f.kubeconfigOut
			if out == "" {
				out = filepath.Join(d.Home, "clusters", name+".yaml")
			}
			if err := writePrivate(out, ready); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "k3s is ready on %s. Kubeconfig: %s\n", target.Host, out)
			fmt.Fprintf(w, "Register it with:\n  rmia create cluster --name %s --business-unit <id> --kubeconfig %s\n", name, out)
			return nil
		},
	}
	fl := cmd.Flags()
	f.ssh.bind(fl)
	fl.StringVar(&f.version, "k3s-version", "", "k3s version, such as v1.33.1+k3s1")
	fl.StringVar(&f.channel, "channel", "", "k3s release channel, such as stable or latest")
	fl.BoolVar(&f.traefik, "traefik", false, "keep the Traefik of k3s")
	fl.BoolVar(&f.serviceLB, "servicelb", true, "keep the ServiceLB of k3s")
	fl.StringSliceVar(&f.tlsSANs, "tls-san", nil, "other names of the API server certificate")
	fl.StringSliceVar(&f.nodeLabels, "node-label", nil, "label of the node, key=value")
	fl.StringSliceVar(&f.hubCIDRs, "hub-cidr", nil, "address or CIDR of the hub, allowed on port 6443")
	fl.StringVar(&f.endpoint, "endpoint", "", "public address of the API server (default the host)")
	fl.StringVar(&f.kubeconfigOut, "kubeconfig-out", "", "where to write the kubeconfig (default ~/.rmia/clusters/<host>.yaml)")
	fl.DurationVar(&f.wait, "wait", 5*time.Minute, "how long to wait for the node to be ready")
	cmd.MarkFlagsMutuallyExclusive("k3s-version", "channel")
	_ = cmd.MarkFlagRequired("host")
	_ = cmd.MarkFlagRequired("user")
	return cmd
}

func writePrivate(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o600)
}
