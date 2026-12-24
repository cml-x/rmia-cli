package k3s

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cml-x/rmia-cli/internal/remote"
)

// fakeHost answers each command from the first rule whose fragment the command holds.
type fakeHost struct {
	fail     string // a command holding this fragment ends with status 1
	rules    [][2]string
	commands []string
	stdins   []string
}

func (h *fakeHost) Run(_ context.Context, command string, stdin io.Reader) ([]byte, error) {
	h.commands = append(h.commands, command)
	in := ""
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		in = string(b)
	}
	h.stdins = append(h.stdins, in)
	if h.fail != "" && strings.Contains(command, h.fail) {
		return nil, &remote.CommandError{ExitStatus: 1, Stderr: "not found"}
	}
	for _, r := range h.rules {
		if strings.Contains(command, r[0]) {
			return []byte(r[1]), nil
		}
	}
	return nil, nil
}

func (h *fakeHost) ran(fragment string) (int, string) {
	for i, c := range h.commands {
		if strings.Contains(c, fragment) {
			return i, h.stdins[i]
		}
	}
	return -1, ""
}

func linuxHost() *fakeHost {
	return &fakeHost{rules: [][2]string{
		{"uname -s", "Linux\nx86_64\nUbuntu 24.04 LTS\n4\n7.7Gi\n60G\nparis-1\n"},
		{"sha256sum", "abc123  /var/tmp/rmia-k3s-install.sh\n"},
		{"k3s kubectl get node", "True"},
		{"cat '/etc/rancher/k3s/k3s.yaml'", "kubeconfig"},
	}}
}

func TestInstallRunsTheStepsInOrder(t *testing.T) {
	host := linuxHost()
	var log strings.Builder
	got, err := Installer{Runner: host, Log: &log, Poll: time.Millisecond}.Install(context.Background(), InstallOptions{
		Version:  "v1.33.1+k3s1",
		HubCIDRs: []string{"203.0.113.10/32"},
		Server:   ServerOptions{TLSSANs: []string{"198.51.100.7"}, ServiceLB: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "kubeconfig" {
		t.Fatalf("kubeconfig = %q", got)
	}

	cfg, cfgIn := host.ran("config.yaml.rmia-tmp")
	script, _ := host.ran("INSTALL_K3S_VERSION='v1.33.1+k3s1' sh /var/tmp/rmia-k3s-install.sh server")
	fw, fwIn := host.ran("sh -s")
	if cfg < 0 || script < 0 || fw < 0 || !(cfg < script && script < fw) {
		t.Fatalf("steps out of order:\n%s", strings.Join(host.commands, "\n"))
	}
	if cfgIn != "disable:\n- traefik\ntls-san:\n- 198.51.100.7\n" {
		t.Fatalf("config.yaml = %q", cfgIn)
	}
	if restart, _ := host.ran("systemctl restart k3s"); restart >= 0 {
		t.Fatal("a first install restarted k3s")
	}
	if !strings.Contains(fwIn, "ufw allow from '203.0.113.10/32' to any port 6443 proto tcp") {
		t.Fatalf("firewall script = %q", fwIn)
	}
	if !strings.Contains(log.String(), "sha256 abc123") || !strings.Contains(log.String(), "Ubuntu 24.04 LTS") {
		t.Fatalf("log = %q", log.String())
	}
}

func TestInstallRefusesAHostThatIsNotLinux(t *testing.T) {
	host := &fakeHost{rules: [][2]string{{"uname -s", "Darwin\narm64\n\n8\n16Gi\n100G\nmac\n"}}}
	_, err := Installer{Runner: host, Log: io.Discard}.Install(context.Background(), InstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "Darwin") {
		t.Fatalf("err = %v", err)
	}
	if len(host.commands) != 1 {
		t.Fatalf("ran more than the check: %v", host.commands)
	}
}

func TestInstallRefusesAnAddressThatIsNotOne(t *testing.T) {
	_, err := Installer{Runner: linuxHost(), Log: io.Discard}.Install(context.Background(), InstallOptions{HubCIDRs: []string{"1.2.3.4; reboot"}})
	if err == nil || !strings.Contains(err.Error(), "neither an address nor a CIDR") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallStopsWhenTheNodeIsNeverReady(t *testing.T) {
	host := linuxHost()
	host.rules[2] = [2]string{"k3s kubectl get node", "False"}
	_, err := Installer{Runner: host, Log: io.Discard, Poll: time.Millisecond}.Install(context.Background(), InstallOptions{Wait: 20 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigKeepsTraefikAndDropsServiceLBOnRequest(t *testing.T) {
	data, err := ServerOptions{Traefik: true, NodeLabels: []string{"rmia.io/role=edge"}}.ConfigYAML()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "disable:\n- servicelb\nnode-label:\n- rmia.io/role=edge\n" {
		t.Fatalf("config.yaml = %q", data)
	}
}

func TestInstallRestartsK3sWhenItRunsAnOlderConfiguration(t *testing.T) {
	for _, c := range []struct {
		current, dates string
		write, restart bool
	}{
		{"tls-san:\n- 198.51.100.7\n", "stale", true, true},
		{"disable:\n- traefik\ntls-san:\n- 198.51.100.7\n", "current", false, false},
		// An earlier run wrote the file and stopped before restarting k3s.
		{"disable:\n- traefik\ntls-san:\n- 198.51.100.7\n", "stale", false, true},
	} {
		host := linuxHost()
		host.rules = append([][2]string{
			{"cat '/etc/rancher/k3s/config.yaml' 2>/dev/null", c.current},
			{"ActiveEnterTimestamp", c.dates},
		}, host.rules...)
		var log strings.Builder
		_, err := Installer{Runner: host, Log: &log, Poll: time.Millisecond}.Install(context.Background(), InstallOptions{
			Server: ServerOptions{TLSSANs: []string{"198.51.100.7"}, ServiceLB: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		script, _ := host.ran("sh /var/tmp/rmia-k3s-install.sh server")
		restart, _ := host.ran("systemctl restart k3s")
		write, _ := host.ran("config.yaml.rmia-tmp")
		if (write >= 0) != c.write {
			t.Fatalf("from %q: written = %v", c.current, write >= 0)
		}
		if c.restart != (restart > script) || c.restart != strings.Contains(log.String(), "restarting k3s") {
			t.Fatalf("from %q, %s: restart = %v\n%s", c.current, c.dates, restart >= 0, strings.Join(host.commands, "\n"))
		}
	}
}

func TestInstallWarnsWhenTheFirewallIsNotActive(t *testing.T) {
	for status, warns := range map[string]bool{"Status: active\n\nTo Action From\n": false, "Status: inactive\n": true, "": true} {
		h := linuxHost()
		h.rules = append(h.rules, [2]string{"ufw status", status})
		var log strings.Builder
		if _, err := (Installer{Runner: h, Log: &log, Poll: time.Millisecond}).Install(context.Background(), InstallOptions{}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(log.String(), "Warning: ufw is not active"); got != warns {
			t.Errorf("status %q: warned = %v", status, got)
		}
	}
}
