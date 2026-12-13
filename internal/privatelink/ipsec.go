package privatelink

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/cml-x/rmia-cli/internal/host"
	"github.com/cml-x/rmia-cli/internal/remote"
)

const sharedKeyPlaceholder = `"<the shared key>"`

type ipsec struct{}

func (ipsec) install(ctx context.Context, r remote.Runner, link Link, o Options) (Result, error) {
	if left := unfilled(link.Config, strings.Trim(sharedKeyPlaceholder, `"`)); len(left) > 0 {
		return Result{}, fmt.Errorf("the file still holds %s: complete the link in the console, then download it again", strings.Join(left, ", "))
	}
	config := link.Config
	if strings.Contains(config, sharedKeyPlaceholder) {
		key := bytes.TrimSpace(o.SharedKey)
		if len(key) == 0 {
			return Result{}, errors.New("the file leaves the shared key to fill: give it with --psk-file")
		}
		// The 0s form of swanctl (base64) carries any key without quoting.
		config = strings.Replace(config, sharedKeyPlaceholder, "0s"+base64.StdEncoding.EncodeToString(key), 1)
	}
	name := safeName(firstOf(o.Name, link.Name), 64)
	file := "/etc/swanctl/conf.d/" + name + ".conf"
	res := Result{Engine: IPsec, Name: link.Name, Port: "500, 4500"}

	err := host.Run(ctx, o.Log, []host.Step{
		{Name: "Installing strongSwan", Run: func(ctx context.Context) error {
			return host.Install(ctx, r, host.Packages{
				Commands: []string{"swanctl"}, Apt: []string{"strongswan-swanctl", "charon-systemd"}, Dnf: []string{"strongswan"},
			})
		}},
		{Name: "Writing " + file, Run: func(ctx context.Context) error {
			// The file goes through standard input: the shared key is never on a command line.
			return remote.WriteFile(ctx, r, file, 0o600, []byte(config))
		}},
		{Name: "Opening UDP 500 and 4500", Run: func(ctx context.Context) error {
			return host.Allow(ctx, r, host.Port{Port: "500", Proto: "udp"}, host.Port{Port: "4500", Proto: "udp"})
		}},
		{Name: "Loading the connection", Run: func(ctx context.Context) error {
			// Debian names the service strongswan, older releases strongswan-swanctl.
			_, err := r.Run(ctx, "(systemctl enable --now strongswan >/dev/null 2>&1 || systemctl enable --now strongswan-swanctl >/dev/null 2>&1) && swanctl --load-all >/dev/null", nil)
			return err
		}},
		{Name: "Reading the state of the tunnel", Run: func(ctx context.Context) error {
			out, err := r.Run(ctx, "swanctl --list-sas --ike "+remote.Quote(link.Name)+" 2>/dev/null || true", nil)
			res.Connected = strings.Contains(string(out), "ESTABLISHED")
			return err
		}},
	})
	return res, err
}
