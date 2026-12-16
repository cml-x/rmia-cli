package k3s

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cml-x/rmia-cli/internal/host"
	"github.com/cml-x/rmia-cli/internal/remote"
)

const (
	nodeTokenPath = "/var/lib/rancher/k3s/server/node-token"
	// A drop-in of the server's configuration, apart from the config.yaml that rmia remote cluster init writes.
	nodesConfigPath = "/etc/rancher/k3s/config.yaml.d/10-nodes.yaml"
)

// JoinOptions describe the agent to add. The addresses are public IPs: nodes that only have
// public addresses reach each other across the Internet.
type JoinOptions struct {
	ServerAddress string
	AgentAddress  string
	NodeLabels    []string
	Wait          time.Duration
}

// Joiner adds a k3s agent to the cluster of a server. Like the installation, each step keeps what
// is in place and can be run again.
type Joiner struct {
	Server remote.Runner // both run as root
	Agent  remote.Runner
	Log    io.Writer
	Poll   time.Duration
}

// Join runs the steps and returns the name of the new node.
func (j Joiner) Join(ctx context.Context, o JoinOptions) (string, error) {
	for _, address := range []string{o.ServerAddress, o.AgentAddress} {
		if err := host.CheckAddress(address); err != nil {
			return "", err
		}
	}
	var server, agent, version string
	err := runSteps(ctx, j.Log, []step{
		{"Checking the server", func(ctx context.Context) error {
			if err := checkHost(ctx, j.Server, j.Log); err != nil {
				return err
			}
			var err error
			if version, err = j.serverVersion(ctx); err != nil {
				return err
			}
			server, err = hostname(ctx, j.Server)
			return err
		}},
		{"Checking the new node", func(ctx context.Context) error {
			if err := checkHost(ctx, j.Agent, j.Log); err != nil {
				return err
			}
			var err error
			if agent, err = hostname(ctx, j.Agent); err != nil {
				return err
			}
			// k3s names a node after its host: two hosts of the same name would be one node.
			if agent == server {
				return fmt.Errorf("the new node and the server are both named %s: rename one of them", agent)
			}
			return nil
		}},
		{"Checking WireGuard on both hosts", func(ctx context.Context) error {
			if err := wireguardModule(ctx, j.Server); err != nil {
				return fmt.Errorf("server: %w", err)
			}
			if err := wireguardModule(ctx, j.Agent); err != nil {
				return fmt.Errorf("new node: %w", err)
			}
			return nil
		}},
		{"Opening the ports between the two", func(ctx context.Context) error {
			if err := host.AllowFrom(ctx, j.Server, []string{o.AgentAddress}, apiPort, kubeletPort, wireguardPort); err != nil {
				return err
			}
			return host.AllowFrom(ctx, j.Agent, []string{o.ServerAddress}, kubeletPort, wireguardPort)
		}},
		{"Checking that the new node reaches the server", func(ctx context.Context) error {
			return j.reachAPI(ctx, o.ServerAddress)
		}},
		{"Running flannel over WireGuard on the server", func(ctx context.Context) error {
			return j.wireguard(ctx, server, o.ServerAddress, o.Wait)
		}},
		{"Installing the k3s agent at the version of the server", func(ctx context.Context) error {
			return j.installAgent(ctx, version, o)
		}},
		{"Waiting for the new node to be ready", func(ctx context.Context) error {
			return waitReady(ctx, j.Server, agent, o.Wait, j.Poll)
		}},
		{"Labelling the new node", func(ctx context.Context) error {
			return j.label(ctx, agent, o.NodeLabels)
		}},
	})
	return agent, err
}

// The agent runs the version of the server: an agent newer than its server is not supported.
func (j Joiner) serverVersion(ctx context.Context) (string, error) {
	installed, err := remote.FileExists(ctx, j.Server, nodeTokenPath)
	if err != nil {
		return "", err
	}
	if !installed {
		return "", fmt.Errorf("no k3s server on this host: run rmia remote cluster init on it first")
	}
	out, err := j.Server.Run(ctx, "k3s --version | head -n 1", nil)
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out))
	if len(f) < 3 {
		return "", fmt.Errorf("unexpected k3s version: %q", out)
	}
	fmt.Fprintf(j.Log, "  k3s %s\n", f[2])
	return f[2], nil
}

// A joining node first reads the CA of the cluster at /cacerts; the same request tells whether the
// agent will get through.
func (j Joiner) reachAPI(ctx context.Context, server string) error {
	url := "https://" + hostPort(server, "6443") + "/cacerts"
	_, err := j.Agent.Run(ctx, "curl -sfk -o /dev/null --max-time 6 "+remote.Quote(url), nil)
	if err != nil {
		return fmt.Errorf("the new node cannot reach %s:6443: %w", server, err)
	}
	return nil
}

// The WireGuard backend of flannel needs the kernel module on every node before it is turned on.
func wireguardModule(ctx context.Context, r remote.Runner) error {
	if _, err := r.Run(ctx, "modprobe wireguard", nil); err != nil {
		return fmt.Errorf("the WireGuard kernel module cannot be loaded: %w", err)
	}
	return nil
}

func hostPort(address, port string) string {
	if strings.Contains(address, ":") {
		return "[" + address + "]:" + port
	}
	return address + ":" + port
}

// wireguard writes the drop-in once; changing it restarts k3s on the server, which the running
// workloads survive.
func (j Joiner) wireguard(ctx context.Context, server, address string, wait time.Duration) error {
	want := fmt.Sprintf("node-external-ip: %s\nflannel-backend: wireguard-native\nflannel-external-ip: true\n", address)
	current, err := j.Server.Run(ctx, "cat "+remote.Quote(nodesConfigPath)+" 2>/dev/null || true", nil)
	if err != nil {
		return err
	}
	if string(current) == want {
		fmt.Fprintln(j.Log, "  already in place")
		return nil
	}
	if err := remote.WriteFile(ctx, j.Server, nodesConfigPath, 0o600, []byte(want)); err != nil {
		return err
	}
	fmt.Fprintln(j.Log, "  restarting k3s on the server")
	// The VXLAN interface of the former backend is left behind by flannel.
	if _, err := j.Server.Run(ctx, "systemctl restart k3s && (ip link delete flannel.1 2>/dev/null || true)", nil); err != nil {
		return err
	}
	return waitReady(ctx, j.Server, server, wait, j.Poll)
}

// installAgent leaves a running agent as it is. The token of the cluster goes from the server to
// the agent through standard input, never on a command line.
func (j Joiner) installAgent(ctx context.Context, version string, o JoinOptions) error {
	out, err := j.Agent.Run(ctx, "systemctl is-active k3s-agent || true", nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) == "active" {
		fmt.Fprintln(j.Log, "  the agent already runs")
		return nil
	}
	if err := downloadScript(ctx, j.Agent, j.Log); err != nil {
		return err
	}
	token, err := remote.ReadFile(ctx, j.Server, nodeTokenPath)
	if err != nil {
		return err
	}
	args := " agent --node-external-ip " + remote.Quote(o.AgentAddress)
	for _, label := range o.NodeLabels {
		args += " --node-label " + remote.Quote(label)
	}
	command := fmt.Sprintf(`K3S_TOKEN="$(cat)" K3S_URL=%s INSTALL_K3S_VERSION=%s sh %s%s`,
		remote.Quote("https://"+hostPort(o.ServerAddress, "6443")), remote.Quote(version), scriptPath, args)
	_, err = j.Agent.Run(ctx, command, bytes.NewReader(bytes.TrimSpace(token)))
	return err
}

// The labels given at installation apply only when the node registers: set them again, so that a
// second run with other labels takes effect.
func (j Joiner) label(ctx context.Context, node string, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	command := "k3s kubectl label node " + remote.Quote(node) + " --overwrite"
	for _, label := range labels {
		command += " " + remote.Quote(label)
	}
	_, err := j.Server.Run(ctx, command+" >/dev/null", nil)
	return err
}
