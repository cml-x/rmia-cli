package k3s

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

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

type step struct {
	name string
	run  func(context.Context) error
}

// Install runs the steps and returns the kubeconfig k3s wrote.
func (i Installer) Install(ctx context.Context, o InstallOptions) ([]byte, error) {
	if o.Version != "" && o.Channel != "" {
		return nil, errors.New("give a version or a channel, not both")
	}
	steps := []step{
		{"Checking the host", i.checkHost},
		{"Writing " + ConfigPath, func(ctx context.Context) error { return i.writeConfig(ctx, o.Server) }},
		{"Downloading the k3s install script", i.downloadScript},
		{"Installing k3s", func(ctx context.Context) error { return i.runScript(ctx, o) }},
		{"Opening port 6443 to the hub", func(ctx context.Context) error { return i.openAPI(ctx, o.HubCIDRs) }},
		{"Waiting for the node to be ready", func(ctx context.Context) error { return i.waitReady(ctx, o.Wait) }},
	}
	for _, s := range steps {
		fmt.Fprintf(i.Log, "> %s\n", s.name)
		if err := s.run(ctx); err != nil {
			return nil, fmt.Errorf("%s: %w", strings.ToLower(s.name[:1])+s.name[1:], err)
		}
	}
	return remote.ReadFile(ctx, i.Runner, KubeconfigPath)
}

func (i Installer) checkHost(ctx context.Context) error {
	out, err := i.Runner.Run(ctx, `uname -s; uname -m; (. /etc/os-release && echo "$PRETTY_NAME"); nproc; free -h | awk '/Mem/{print $2}'; df -h / | awk 'NR==2{print $4}'`, nil)
	if err != nil {
		return err
	}
	f := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(f) < 6 {
		return fmt.Errorf("unexpected answer of the host: %q", out)
	}
	if f[0] != "Linux" {
		return fmt.Errorf("k3s runs on Linux, the host runs %s", f[0])
	}
	fmt.Fprintf(i.Log, "  %s, %s, %s CPU, %s memory, %s free on /\n", f[2], f[1], f[3], f[4], f[5])
	return nil
}

func (i Installer) writeConfig(ctx context.Context, o ServerOptions) error {
	data, err := o.ConfigYAML()
	if err != nil {
		return err
	}
	return remote.WriteFile(ctx, i.Runner, ConfigPath, 0o600, data)
}

func (i Installer) downloadScript(ctx context.Context) error {
	out, err := i.Runner.Run(ctx, fmt.Sprintf("curl -sfL %s -o %s && sha256sum %s",
		remote.Quote(scriptURL), scriptPath, scriptPath), nil)
	if err != nil {
		return err
	}
	if sum := strings.Fields(string(out)); len(sum) > 0 {
		fmt.Fprintf(i.Log, "  sha256 %s\n", sum[0])
	}
	return nil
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

// The rules are stored even while ufw is inactive, so that they hold once it is turned on.
func (i Installer) openAPI(ctx context.Context, cidrs []string) error {
	if len(cidrs) == 0 {
		fmt.Fprintln(i.Log, "  no --hub-cidr: the firewall is left as it is")
		return nil
	}
	var script bytes.Buffer
	script.WriteString("command -v ufw >/dev/null || exit 0\n")
	for _, cidr := range cidrs {
		if err := checkAddress(cidr); err != nil {
			return err
		}
		fmt.Fprintf(&script, "ufw allow from %s to any port 6443 proto tcp >/dev/null\n", remote.Quote(cidr))
	}
	_, err := i.Runner.Run(ctx, "sh -s", &script)
	return err
}

func checkAddress(value string) error {
	if net.ParseIP(value) != nil {
		return nil
	}
	if _, _, err := net.ParseCIDR(value); err == nil {
		return nil
	}
	return fmt.Errorf("%q is neither an address nor a CIDR", value)
}

func (i Installer) waitReady(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		wait = 5 * time.Minute
	}
	poll := i.Poll
	if poll <= 0 {
		poll = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	const ready = `k3s kubectl get node "$(hostname | tr '[:upper:]' '[:lower:]')" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'`
	for {
		out, err := i.Runner.Run(ctx, ready, nil)
		if err == nil && strings.TrimSpace(string(out)) == "True" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the node is not ready after %s", wait)
		case <-time.After(poll):
		}
	}
}
