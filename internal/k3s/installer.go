package k3s

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cml-x/rmia-cli/internal/host"
	"github.com/cml-x/rmia-cli/internal/remote"
)

// InstallOptions choose the k3s server to install. Version and Channel are exclusive; neither
// means the stable channel of the k3s script.
type InstallOptions struct {
	Version  string
	Channel  string
	Server   ServerOptions
	HubCIDRs []string // addresses of the hub allowed on 6443
	Wait     time.Duration
}

// Installer installs or updates a k3s server. Each step keeps what is in place, so that a run
// that stopped half-way can be run again.
type Installer struct {
	Runner remote.Runner // runs as root
	Log    io.Writer
	Poll   time.Duration
}

// Install runs the steps and returns the kubeconfig k3s wrote.
func (i Installer) Install(ctx context.Context, o InstallOptions) ([]byte, error) {
	if o.Version != "" && o.Channel != "" {
		return nil, errors.New("give a version or a channel, not both")
	}
	r := i.Runner
	err := runSteps(ctx, i.Log, []step{
		{"Checking the host", func(ctx context.Context) error { return checkHost(ctx, r, i.Log) }},
		{"Writing " + ConfigPath, func(ctx context.Context) error { return i.writeConfig(ctx, o.Server) }},
		{"Downloading the k3s install script", func(ctx context.Context) error { return downloadScript(ctx, r, i.Log) }},
		{"Installing k3s", func(ctx context.Context) error { return i.runScript(ctx, o) }},
		{"Applying the configuration", func(ctx context.Context) error { return applyConfig(ctx, r, i.Log) }},
		{"Opening port 6443 to the hub", func(ctx context.Context) error { return i.openAPI(ctx, o.HubCIDRs) }},
		{"Waiting for the node to be ready", func(ctx context.Context) error {
			node, err := hostname(ctx, r)
			if err != nil {
				return err
			}
			return waitReady(ctx, r, node, o.Wait, i.Poll)
		}},
	})
	if err != nil {
		return nil, err
	}
	if err := i.warnOpenPorts(ctx); err != nil {
		return nil, err
	}
	return remote.ReadFile(ctx, r, KubeconfigPath)
}

// writeConfig leaves the file untouched when it already says the same, so that its date stays
// that of the last change.
func (i Installer) writeConfig(ctx context.Context, o ServerOptions) error {
	data, err := o.ConfigYAML()
	if err != nil {
		return err
	}
	current, err := i.Runner.Run(ctx, "cat "+remote.Quote(ConfigPath)+" 2>/dev/null || true", nil)
	if err != nil {
		return err
	}
	if string(current) == string(data) {
		return nil
	}
	return remote.WriteFile(ctx, i.Runner, ConfigPath, 0o600, data)
}

// staleCommand prints "stale" when the configuration changed after k3s last started. The script
// leaves a running k3s of the same version as it is, and a run can stop between writing the file
// and the restart: the dates, not this run, tell whether k3s still runs an older configuration.
var staleCommand = `started=$(systemctl show k3s -p ActiveEnterTimestamp --value); ` +
	`if [ -n "$started" ] && [ "$(stat -c %Y ` + remote.Quote(ConfigPath) + `)" -gt "$(date -d "$started" +%s)" ]; ` +
	`then echo stale; else echo current; fi`

func applyConfig(ctx context.Context, r remote.Runner, log io.Writer) error {
	out, err := r.Run(ctx, staleCommand, nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) != "stale" {
		fmt.Fprintln(log, "  k3s runs with it")
		return nil
	}
	fmt.Fprintln(log, "  restarting k3s")
	_, err = r.Run(ctx, "systemctl restart k3s", nil)
	return err
}

func (i Installer) runScript(ctx context.Context, o InstallOptions) error {
	env := ""
	if o.Version != "" {
		env = "INSTALL_K3S_VERSION=" + remote.Quote(o.Version) + " "
	}
	if o.Channel != "" {
		env = "INSTALL_K3S_CHANNEL=" + remote.Quote(o.Channel) + " "
	}
	_, err := i.Runner.Run(ctx, "env "+env+"sh "+scriptPath+" server", nil)
	return err
}

func (i Installer) openAPI(ctx context.Context, cidrs []string) error {
	if len(cidrs) == 0 {
		fmt.Fprintln(i.Log, "  no --hub-cidr: the firewall is left as it is")
		return nil
	}
	return host.AllowFrom(ctx, i.Runner, cidrs, apiPort)
}

// warnOpenPorts comes last, where it is read: without an active ufw the rules hold nothing back.
// ufw is not turned on here, which could cut SSH.
func (i Installer) warnOpenPorts(ctx context.Context) error {
	active, err := host.FirewallActive(ctx, i.Runner)
	if err != nil || active {
		return err
	}
	fmt.Fprintln(i.Log, `Warning: ufw is not active on this host. Unless a firewall of your provider closes them, ports 6443
  (API of the cluster) and 10250 (kubelet) are open to anyone who can reach the host. Allow 6443 from
  the hub only. Before turning ufw on, allow SSH, 80 and 443, and the networks of k3s, 10.42.0.0/16
  and 10.43.0.0/16.`)
	return nil
}
