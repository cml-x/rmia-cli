package k3s

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/cml-x/rmia-cli/internal/remote"
)

// The steps shared by the installation of a server and the join of an agent. Each takes the
// runner of the host it acts on, as root.

type step struct {
	name string
	run  func(context.Context) error
}

func runSteps(ctx context.Context, log io.Writer, steps []step) error {
	for _, s := range steps {
		fmt.Fprintf(log, "> %s\n", s.name)
		if err := s.run(ctx); err != nil {
			return fmt.Errorf("%s: %w", strings.ToLower(s.name[:1])+s.name[1:], err)
		}
	}
	return nil
}

// checkHost prints the facts of a Linux host and refuses another system.
func checkHost(ctx context.Context, r remote.Runner, log io.Writer) error {
	out, err := r.Run(ctx, `uname -s; uname -m; (. /etc/os-release && echo "$PRETTY_NAME"); nproc; free -h | awk '/Mem/{print $2}'; df -h / | awk 'NR==2{print $4}'; hostname`, nil)
	if err != nil {
		return err
	}
	f := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(f) < 7 {
		return fmt.Errorf("unexpected answer of the host: %q", out)
	}
	if f[0] != "Linux" {
		return fmt.Errorf("k3s runs on Linux, the host runs %s", f[0])
	}
	fmt.Fprintf(log, "  %s: %s, %s, %s CPU, %s memory, %s free on /\n", f[6], f[2], f[1], f[3], f[4], f[5])
	return nil
}

func downloadScript(ctx context.Context, r remote.Runner, log io.Writer) error {
	out, err := r.Run(ctx, fmt.Sprintf("curl -sfL %s -o %s && sha256sum %s",
		remote.Quote(scriptURL), scriptPath, scriptPath), nil)
	if err != nil {
		return err
	}
	if sum := strings.Fields(string(out)); len(sum) > 0 {
		fmt.Fprintf(log, "  sha256 %s\n", sum[0])
	}
	return nil
}

// A port rule of ufw: a TCP port, or a UDP range such as 51820:51821.
type portRule struct {
	port, proto string
}

var (
	apiPort       = portRule{"6443", "tcp"}
	kubeletPort   = portRule{"10250", "tcp"}
	wireguardPort = portRule{"51820:51821", "udp"}
)

// allowFrom lets each address into the ports. The rules are stored even while ufw is inactive, so
// that they hold once it is turned on; a host without ufw is left as it is.
func allowFrom(ctx context.Context, r remote.Runner, addresses []string, ports ...portRule) error {
	var script bytes.Buffer
	script.WriteString("command -v ufw >/dev/null || exit 0\n")
	for _, address := range addresses {
		if err := checkAddress(address); err != nil {
			return err
		}
		for _, p := range ports {
			fmt.Fprintf(&script, "ufw allow from %s to any port %s proto %s >/dev/null\n", remote.Quote(address), p.port, p.proto)
		}
	}
	_, err := r.Run(ctx, "sh -s", &script)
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

func hostname(ctx context.Context, r remote.Runner) (string, error) {
	out, err := r.Run(ctx, "hostname", nil)
	return strings.ToLower(strings.TrimSpace(string(out))), err
}

// waitReady asks the server, every poll, whether the node is Ready, until wait has passed.
func waitReady(ctx context.Context, server remote.Runner, node string, wait, poll time.Duration) error {
	if wait <= 0 {
		wait = 5 * time.Minute
	}
	if poll <= 0 {
		poll = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ready := "k3s kubectl get node " + remote.Quote(node) + ` -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'`
	for {
		out, err := server.Run(ctx, ready, nil)
		if err == nil && strings.TrimSpace(string(out)) == "True" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the node %s is not ready after %s", node, wait)
		case <-time.After(poll):
		}
	}
}
