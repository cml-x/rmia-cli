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

type installK3sFlags struct {
	ssh                     sshFlags
	version, channel        string
	traefik, serviceLB      bool
	tlsSANs, nodeLabels     []string
	hubCIDRs                []string
	endpoint, kubeconfigOut string
	wait                    time.Duration
}

func newRemoteClusterInitCommand(d Deps) *cobra.Command {
	var f installK3sFlags
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Install a k3s server on a host over SSH, with the official k3s script",
		Long: `Installs a k3s server on a host reached over SSH: checks the host, runs the official script
of get.k3s.io (its sha256 is printed), writes /etc/rancher/k3s/config.yaml from the options,
allows the hub (--hub-cidr) on port 6443 with ufw, and waits for the node to be ready. ufw is
never turned on: while it is inactive the rule has no effect, and a warning says so.

The kubeconfig it writes names the public address of the server, ready for rmia cluster create.
The Traefik of k3s is kept: it publishes the gateways of the platform on ports 80 and 443.
--traefik=false leaves it out.

The server is recorded on this machine, with its user and key, and becomes the current server:
the next commands of rmia remote act on it without --host.

Needs:    --host; --user the first time; SSH access with a key (--ssh-key, the key of rmia remote
          init, or the SSH agent), the host in known_hosts or --accept-new-host; a user other than
          root needs sudo without password.
Writes:   k3s on the host; the kubeconfig in --kubeconfig-out, default ~/.rmia/clusters/<host>.yaml;
          the server, as the current one, in ~/.rmia/remote/servers.json.
Prints:   the path of the kubeconfig and the rmia cluster create command to run.
Again:    safe; options changed (--traefik, --servicelb, --node-label) are written and k3s
          restarts to apply them, also after a run that stopped half-way; give the same --k3s-version, otherwise the
          script moves k3s to the latest stable release. --traefik=false on a cluster that had
          Traefik removes it with its CRDs and every IngressRoute.
Next:     rmia cluster create, then rmia remote server add for more machines.`,
		Example: `  rmia remote cluster init --host 203.0.113.10 --user ubuntu
  rmia remote cluster init --host 203.0.113.10 --user ubuntu --k3s-version v1.33.1+k3s1 --hub-cidr 192.0.2.0/24`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := f.ssh.resolve(cmd, d)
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
			if err := f.ssh.record(cmd, d, "k3s server", true); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "k3s is ready on %s. Kubeconfig: %s\n", target.Host, out)
			fmt.Fprintf(w, "%s is now the current server of rmia remote, such as: rmia remote kubectl get node\n", target.Host)
			fmt.Fprintf(w, "Register it with:\n  rmia cluster create --name %s --business-unit <id> --kubeconfig %s\n", name, out)
			return nil
		},
	}
	fl := cmd.Flags()
	f.ssh.bind(fl, "address of the server to install, host or host:port")
	fl.StringVar(&f.version, "k3s-version", "", "k3s version, such as v1.33.1+k3s1")
	fl.StringVar(&f.channel, "channel", "", "k3s release channel, such as stable or latest")
	fl.BoolVar(&f.traefik, "traefik", true, "keep the Traefik of k3s, which publishes the gateways of the platform on ports 80 and 443")
	fl.BoolVar(&f.serviceLB, "servicelb", true, "keep the ServiceLB of k3s")
	fl.StringSliceVar(&f.tlsSANs, "tls-san", nil, "other names of the API server certificate")
	fl.StringSliceVar(&f.nodeLabels, "node-label", nil, "label of the node, key=value")
	fl.StringSliceVar(&f.hubCIDRs, "hub-cidr", nil, "address or CIDR of the hub, allowed on port 6443")
	fl.StringVar(&f.endpoint, "endpoint", "", "public address of the API server (default the host)")
	fl.StringVar(&f.kubeconfigOut, "kubeconfig-out", "", "where to write the kubeconfig (default ~/.rmia/clusters/<host>.yaml)")
	fl.DurationVar(&f.wait, "wait", 5*time.Minute, "how long to wait for the node to be ready")
	cmd.MarkFlagsMutuallyExclusive("k3s-version", "channel")
	requireFlags(cmd, "host")
	return cmd
}

func writePrivate(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o600)
}
