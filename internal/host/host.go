// Package host holds what every installation does on a host: run named steps, open ports with
// ufw, install packages. Each function takes the runner of the host, as root.
package host

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/cml-x/rmia-cli/internal/remote"
)

type Step struct {
	Name string
	Run  func(context.Context) error
}

// Run prints each step before running it and stops at the first that fails.
func Run(ctx context.Context, log io.Writer, steps []Step) error {
	for _, s := range steps {
		fmt.Fprintf(log, "> %s\n", s.Name)
		if err := s.Run(ctx); err != nil {
			return fmt.Errorf("%s: %w", strings.ToLower(s.Name[:1])+s.Name[1:], err)
		}
	}
	return nil
}

// Port is a port rule of ufw: a port or a range such as 51820:51821, and its protocol.
type Port struct {
	Port, Proto string
}

// AllowFrom lets each address into the ports. The rules are stored even while ufw is inactive,
// so that they hold once it is turned on; a host without ufw is left as it is.
func AllowFrom(ctx context.Context, r remote.Runner, addresses []string, ports ...Port) error {
	var script bytes.Buffer
	script.WriteString("command -v ufw >/dev/null || exit 0\n")
	for _, address := range addresses {
		if err := CheckAddress(address); err != nil {
			return err
		}
		for _, p := range ports {
			fmt.Fprintf(&script, "ufw allow from %s to any port %s proto %s >/dev/null\n", remote.Quote(address), p.Port, p.Proto)
		}
	}
	return runScript(ctx, r, &script)
}

// FirewallActive tells whether ufw is installed and turned on.
func FirewallActive(ctx context.Context, r remote.Runner) (bool, error) {
	out, err := r.Run(ctx, "LC_ALL=C ufw status 2>/dev/null || true", nil)
	return strings.HasPrefix(string(out), "Status: active"), err
}

// Allow lets anyone into the ports, for a peer whose address is not fixed.
func Allow(ctx context.Context, r remote.Runner, ports ...Port) error {
	var script bytes.Buffer
	script.WriteString("command -v ufw >/dev/null || exit 0\n")
	for _, p := range ports {
		fmt.Fprintf(&script, "ufw allow %s/%s >/dev/null\n", p.Port, p.Proto)
	}
	return runScript(ctx, r, &script)
}

// CheckAddress refuses what is neither an IP nor a CIDR.
func CheckAddress(value string) error {
	if net.ParseIP(value) != nil {
		return nil
	}
	if _, _, err := net.ParseCIDR(value); err == nil {
		return nil
	}
	return fmt.Errorf("%q is neither an address nor a CIDR", value)
}

// Packages names what to install on the Debian family (apt) and the Red Hat family (dnf, yum),
// and the commands whose presence means it is already there.
type Packages struct {
	Commands []string
	Apt      []string
	Dnf      []string
}

func Install(ctx context.Context, r remote.Runner, p Packages) error {
	var script bytes.Buffer
	present := make([]string, 0, len(p.Commands))
	for _, c := range p.Commands {
		present = append(present, "command -v "+remote.Quote(c)+" >/dev/null")
	}
	if len(present) > 0 {
		fmt.Fprintf(&script, "if %s; then exit 0; fi\n", strings.Join(present, " && "))
	}
	fmt.Fprintf(&script, `if command -v apt-get >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -q >/dev/null && apt-get install -y -q %s >/dev/null
elif command -v dnf >/dev/null; then
  dnf install -y -q %s >/dev/null
elif command -v yum >/dev/null; then
  yum install -y -q %s >/dev/null
else
  echo "no apt-get, dnf or yum on this host" >&2; exit 3
fi
`, quoteAll(p.Apt), quoteAll(p.Dnf), quoteAll(p.Dnf))
	return runScript(ctx, r, &script)
}

func quoteAll(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = remote.Quote(v)
	}
	return strings.Join(quoted, " ")
}

func runScript(ctx context.Context, r remote.Runner, script io.Reader) error {
	_, err := r.Run(ctx, "sh -s", script)
	return err
}
