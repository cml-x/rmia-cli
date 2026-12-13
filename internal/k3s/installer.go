package k3s

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	return remote.ReadFile(ctx, r, KubeconfigPath)
}

func (i Installer) writeConfig(ctx context.Context, o ServerOptions) error {
	data, err := o.ConfigYAML()
	if err != nil {
		return err
	}
	return remote.WriteFile(ctx, i.Runner, ConfigPath, 0o600, data)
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
