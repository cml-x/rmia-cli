package cli

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/k3s"
	"github.com/cml-x/rmia-cli/internal/remote"
)

type addNodeFlags struct {
	ssh        sshFlags
	serverHost string
	nodeLabels []string
	wait       time.Duration
}

func newRemoteServerAddCommand(d Deps) *cobra.Command {
	var f addNodeFlags
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add a host to the k3s cluster of a server, as an agent",
		Long: `Adds a host (--host) to the cluster of a k3s server installed with rmia remote cluster init:
--server-host, or the current server of rmia remote use. Each is reached with the user and key
recorded for it; a host rmia does not know yet takes --user and --ssh-key, else those of the server.

The two hosts are taken to have public addresses only: each lets the other into the ports k3s
needs, and the traffic between their pods runs over WireGuard. Turning WireGuard on restarts k3s
on the server once. The agent gets the k3s version of the server.

Needs:    a server installed with rmia remote cluster init; --host; SSH access to both with a key,
          the hosts in known_hosts or --accept-new-host.
Writes:   k3s as an agent on --host; firewall rules on both hosts; the host in ~/.rmia/config.json.
Prints:   the name of the node once it is ready.
Again:    safe; a node already in the cluster is kept.`,
		Example: `  rmia remote server add --host 203.0.113.11
  rmia remote server add --server-host 203.0.113.10 --host 203.0.113.12 --user ubuntu --node-label zone=b`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			srv := sshFlags{host: f.serverHost, knownHosts: f.ssh.knownHosts, acceptNewHost: f.ssh.acceptNewHost}
			if srv.host == "" {
				if c.RemoteServer == "" {
					return noCurrentServer(c)
				}
				srv.host = c.RemoteServer
			}
			if known, ok := c.RemoteServerOf(srv.host); ok {
				srv.fill(known)
			}
			srv.fill(config.RemoteServer{User: f.ssh.user, SSHKey: f.ssh.key})
			if known, ok := c.RemoteServerOf(f.ssh.host); ok {
				f.ssh.fill(known)
			}
			f.ssh.fill(config.RemoteServer{User: srv.user, SSHKey: srv.key})
			serverTarget, err := srv.target(d.Home)
			if err != nil {
				return err
			}
			agentTarget, err := f.ssh.target(d.Home)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "On %s@%s, into the cluster of %s@%s\n", agentTarget.User, agentTarget.Host, serverTarget.User, serverTarget.Host)

			serverAddress, err := publicAddress(cmd.Context(), serverTarget.Hostname())
			if err != nil {
				return err
			}
			agentAddress, err := publicAddress(cmd.Context(), agentTarget.Hostname())
			if err != nil {
				return err
			}

			server, err := d.Dialer.Dial(cmd.Context(), serverTarget)
			if err != nil {
				return err
			}
			defer server.Close()
			agent, err := d.Dialer.Dial(cmd.Context(), agentTarget)
			if err != nil {
				return err
			}
			defer agent.Close()

			joiner := k3s.Joiner{
				Server: remote.AsRoot(server, serverTarget.User),
				Agent:  remote.AsRoot(agent, agentTarget.User),
				Log:    cmd.ErrOrStderr(),
			}
			node, err := joiner.Join(cmd.Context(), k3s.JoinOptions{
				ServerAddress: serverAddress,
				AgentAddress:  agentAddress,
				NodeLabels:    f.nodeLabels,
				Wait:          f.wait,
			})
			if err != nil {
				return err
			}
			if err := f.ssh.record(cmd, d, "k3s agent of "+serverTarget.Host, false); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Node %s (%s) is ready in the cluster of %s\n", node, agentTarget.Host, serverTarget.Host)
			return nil
		},
	}
	fl := cmd.Flags()
	f.ssh.bind(fl, "address of the server to add, host or host:port")
	fl.StringVar(&f.serverHost, "server-host", "", "address of the k3s server (default the current server of rmia remote use)")
	fl.StringSliceVar(&f.nodeLabels, "node-label", nil, "label of the new node, key=value")
	fl.DurationVar(&f.wait, "wait", 5*time.Minute, "how long to wait for each node to be ready")
	requireFlags(cmd, "host")
	return cmd
}

// publicAddress is the IP of a host given by name or address; k3s takes an IP as external address.
func publicAddress(ctx context.Context, host string) (string, error) {
	if net.ParseIP(host) != nil {
		return host, nil
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return "", fmt.Errorf("%s cannot be resolved: %w", host, err)
	}
	if len(ips) == 0 {
		return "", fmt.Errorf("%s has no address", host)
	}
	for _, ip := range ips {
		if ip.To4() != nil {
			return ip.String(), nil
		}
	}
	return ips[0].String(), nil
}
