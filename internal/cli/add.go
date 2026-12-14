package cli

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/k3s"
	"github.com/cml-x/rmia-cli/internal/remote"
)

func newAddCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "add",
		Short:   "Add machines to your clusters",
		Long:    "Adds machines to a cluster installed with rmia install k3s. See rmia add node.",
		Example: "  rmia add node --server-host 203.0.113.10 --host 203.0.113.11 --user ubuntu",
	}
	cmd.AddCommand(newAddNodeCommand(d))
	return cmd
}

type addNodeFlags struct {
	ssh        sshFlags
	serverHost string
	nodeLabels []string
	wait       time.Duration
}

func newAddNodeCommand(d Deps) *cobra.Command {
	var f addNodeFlags
	cmd := &cobra.Command{
		Use:   "node",
		Short: "Add a host to the k3s cluster of a server, as an agent",
		Long: `Adds a host to the cluster of a k3s server installed with rmia install k3s. Both are
reached over SSH with the same user and key.

The two hosts are taken to have public addresses only: each lets the other into the ports k3s
needs, and the traffic between their pods runs over WireGuard. Turning WireGuard on restarts k3s
on the server once. The agent gets the k3s version of the server.

Needs:    a server installed with rmia install k3s; SSH access to the host with a key (--ssh-key or the SSH agent), the host in known_hosts or --accept-new-host, the same user and key for both hosts.
Writes:   k3s as an agent on --host; firewall rules on both hosts.
Prints:   the name of the node once it is ready.
Again:    safe; a node already in the cluster is kept.`,
		Example: `  rmia add node --server-host 203.0.113.10 --host 203.0.113.11 --user ubuntu
  rmia add node --server-host 203.0.113.10 --host 203.0.113.12 --user ubuntu --node-label zone=b`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			agentTarget, err := f.ssh.target()
			if err != nil {
				return err
			}
			serverTarget := agentTarget
			serverTarget.Host = f.serverHost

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
			fmt.Fprintf(cmd.OutOrStdout(), "Node %s (%s) is ready in the cluster of %s\n", node, agentTarget.Host, serverTarget.Host)
			return nil
		},
	}
	fl := cmd.Flags()
	f.ssh.bind(fl)
	fl.StringVar(&f.serverHost, "server-host", "", "address of the k3s server, host or host:port")
	fl.StringSliceVar(&f.nodeLabels, "node-label", nil, "label of the new node, key=value")
	fl.DurationVar(&f.wait, "wait", 5*time.Minute, "how long to wait for each node to be ready")
	requireFlags(cmd, "server-host", "host", "user")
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
