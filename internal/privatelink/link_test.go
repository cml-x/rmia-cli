package privatelink

import (
	"context"
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

// What the console gives, as private-link-setup.ts writes it.
const wireguardFile = `# Remote side of the link "partner-dc" with the environment prod.
# Load it with: wg-quick up <this file>
#
# Once it is up, give back to the environment:
#   - the public address or name this host is reached at
#   - the public key of this side:  wg show <interface> public-key

[Interface]
# The private key of this side. Make one with: wg genkey
PrivateKey = <private key of the remote side>
ListenPort = 51830
Address = 10.250.0.1/32

[Peer]
# The environment. It opens the tunnel and keeps it open: no endpoint to set here.
PublicKey = c2VydmVyLXB1YmxpYy1rZXktYmFzZTY0LXZhbHVlCg=
AllowedIPs = 10.250.0.2/32
`

const ipsecFile = `# Remote side of the link "partner-dc" with the environment prod.
# strongSwan (swanctl). Place it in /etc/swanctl/conf.d/ then run: swanctl --load-all

connections {
  partner-dc {
    version = 2
    local {
      auth = psk
      id = gw.partner.example
    }
    remote {
      auth = psk
      id = partner-dc@prod
    }
  }
}

secrets {
  ike-partner-dc {
    id-local = gw.partner.example
    id-remote = partner-dc@prod
    secret = "<the shared key>"
  }
}
`

type fakeHost struct {
	rules    [][2]string
	commands []string
	stdins   []string
}

func (h *fakeHost) Run(_ context.Context, command string, stdin io.Reader) ([]byte, error) {
	in := ""
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		in = string(b)
	}
	h.commands = append(h.commands, command)
	h.stdins = append(h.stdins, in)
	for _, r := range h.rules {
		if strings.Contains(command, r[0]) {
			return []byte(r[1]), nil
		}
	}
	return nil, nil
}

func (h *fakeHost) all() string {
	var b strings.Builder
	for i, c := range h.commands {
		b.WriteString(c + "\n" + h.stdins[i] + "\n")
	}
	return b.String()
}

func TestParseReadsTheLinkOfTheFile(t *testing.T) {
	link, err := Parse([]byte(strings.ReplaceAll(wireguardFile, "\n", "\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	if link.Engine != WireGuard || link.Name != "partner-dc" || link.Environment != "prod" || link.ListenPort != "51830" {
		t.Fatalf("link = %+v", link)
	}
	if link, _ := Parse([]byte(ipsecFile)); link.Engine != IPsec {
		t.Fatalf("engine = %s", link.Engine)
	}
	if _, err := Parse([]byte("[Interface]\n")); err == nil {
		t.Fatal("a file without its header was read")
	}
}

func TestWireGuardMakesTheKeyOnTheHostAndKeepsIt(t *testing.T) {
	link, _ := Parse([]byte(wireguardFile))
	h := &fakeHost{rules: [][2]string{
		{"wg genkey", "changed\n"},
		{"public-key", "cHVibGljLWtleQ==\n" + "c2VydmVyLXB1YmxpYy1rZXktYmFzZTY0LXZhbHVlCg=\t0\n"},
	}}
	res, err := Install(context.Background(), h, link, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.PublicKey != "cHVibGljLWtleQ==" || res.Connected || res.Name != "partner-dc" {
		t.Fatalf("result = %+v", res)
	}
	log := h.all()
	for _, want := range []string{
		"[ -s '/etc/wireguard/partner-dc.key' ] || wg genkey > '/etc/wireguard/partner-dc.key'",
		"ufw allow 51830/udp",
		"systemctl enable wg-quick@partner-dc >/dev/null 2>&1 && systemctl restart wg-quick@partner-dc",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in:\n%s", want, log)
		}
	}
}

func TestWireGuardDoesNotRestartAnUnchangedTunnel(t *testing.T) {
	link, _ := Parse([]byte(wireguardFile))
	h := &fakeHost{rules: [][2]string{{"wg genkey", "same\n"}, {"public-key", "k\npeer\t1765612800\n"}}}
	res, err := Install(context.Background(), h, link, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.all(), "systemctl restart") || !res.Connected {
		t.Fatalf("connected = %v\n%s", res.Connected, h.all())
	}
}

func TestWireGuardRefusesAFileLeftIncomplete(t *testing.T) {
	link, _ := Parse([]byte(strings.Replace(wireguardFile, "AllowedIPs = 10.250.0.2/32", "AllowedIPs = <address>", 1)))
	_, err := Install(context.Background(), &fakeHost{}, link, Options{})
	if err == nil || !strings.Contains(err.Error(), "<address>") {
		t.Fatalf("err = %v", err)
	}
}

func TestIPsecWritesTheSharedKeyThroughStandardInput(t *testing.T) {
	link, _ := Parse([]byte(ipsecFile))
	h := &fakeHost{rules: [][2]string{{"--list-sas", "partner-dc: #1, ESTABLISHED, IKEv2\n"}}}
	res, err := Install(context.Background(), h, link, Options{SharedKey: []byte("s3cret \"key\"\n")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Connected {
		t.Fatal("not connected")
	}
	want := "secret = 0s" + base64.StdEncoding.EncodeToString([]byte(`s3cret "key"`))
	found := false
	for i, c := range h.commands {
		if strings.Contains(c, "s3cret") {
			t.Fatalf("the key is on a command line: %s", c)
		}
		if strings.Contains(c, "/etc/swanctl/conf.d/partner-dc.conf") && strings.Contains(h.stdins[i], want) {
			found = true
		}
	}
	if !found {
		t.Fatalf("key not written:\n%s", h.all())
	}
	if !strings.Contains(h.all(), "ufw allow 500/udp") || !strings.Contains(h.all(), "swanctl --load-all") {
		t.Fatalf("commands:\n%s", h.all())
	}
}

func TestIPsecNeedsTheSharedKey(t *testing.T) {
	link, _ := Parse([]byte(ipsecFile))
	_, err := Install(context.Background(), &fakeHost{}, link, Options{})
	if err == nil || !strings.Contains(err.Error(), "--psk-file") {
		t.Fatalf("err = %v", err)
	}
}

func TestSafeNameFitsAnInterface(t *testing.T) {
	if got := safeName("partner datacenter/east", 15); got != "partner-datacen" {
		t.Fatal(got)
	}
}
