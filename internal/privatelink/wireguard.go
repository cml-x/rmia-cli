package privatelink

import (
	"context"
	"fmt"
	"strings"

	"github.com/cml-x/rmia-cli/internal/host"
	"github.com/cml-x/rmia-cli/internal/remote"
)

const privateKeyPlaceholder = "<private key of the remote side>"

type wireguard struct{}

func (wireguard) install(ctx context.Context, r remote.Runner, link Link, o Options) (Result, error) {
	if left := unfilled(link.Config, privateKeyPlaceholder); len(left) > 0 {
		return Result{}, fmt.Errorf("the file still holds %s: complete the link in the console, then download it again", strings.Join(left, ", "))
	}
	// wg-quick names the interface after its file, 15 characters at most.
	name := safeName(firstOf(o.Name, link.Name), 15)
	dir := "/etc/wireguard/"
	conf, key, template := dir+name+".conf", dir+name+".key", dir+name+".conf.rmia"
	unit := "wg-quick@" + name
	res := Result{Engine: WireGuard, Name: name, Port: link.ListenPort}
	var changed bool

	err := host.Run(ctx, o.Log, []host.Step{
		{Name: "Installing wireguard-tools", Run: func(ctx context.Context) error {
			return host.Install(ctx, r, host.Packages{
				Commands: []string{"wg", "wg-quick"}, Apt: []string{"wireguard-tools"}, Dnf: []string{"wireguard-tools"},
			})
		}},
		{Name: "Writing " + conf, Run: func(ctx context.Context) error {
			if err := remote.WriteFile(ctx, r, template, 0o600, []byte(link.Config)); err != nil {
				return err
			}
			// The private key is made on the host, once, and never leaves it.
			out, err := r.Run(ctx, fmt.Sprintf(`set -e
umask 077
[ -s %[1]s ] || wg genkey > %[1]s
sed "s|^PrivateKey = .*|PrivateKey = $(cat %[1]s)|" %[2]s > %[3]s.new
rm -f %[2]s
if cmp -s %[3]s.new %[3]s; then rm -f %[3]s.new; echo same; else mv %[3]s.new %[3]s; echo changed; fi`,
				remote.Quote(key), remote.Quote(template), remote.Quote(conf)), nil)
			changed = strings.TrimSpace(string(out)) == "changed"
			return err
		}},
		{Name: "Opening the port of the tunnel", Run: func(ctx context.Context) error {
			if link.ListenPort == "" {
				return nil
			}
			return host.Allow(ctx, r, host.Port{Port: link.ListenPort, Proto: "udp"})
		}},
		{Name: "Starting " + unit, Run: func(ctx context.Context) error {
			action := "start"
			if changed {
				action = "restart"
			}
			_, err := r.Run(ctx, "systemctl enable "+unit+" >/dev/null 2>&1 && systemctl "+action+" "+unit, nil)
			return err
		}},
		{Name: "Reading the state of the tunnel", Run: func(ctx context.Context) error {
			out, err := r.Run(ctx, "wg show "+remote.Quote(name)+" public-key && wg show "+remote.Quote(name)+" latest-handshakes", nil)
			if err != nil {
				return err
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			res.PublicKey = strings.TrimSpace(lines[0])
			for _, l := range lines[1:] {
				if f := strings.Fields(l); len(f) == 2 && f[1] != "0" {
					res.Connected = true
				}
			}
			return nil
		}},
	})
	return res, err
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
