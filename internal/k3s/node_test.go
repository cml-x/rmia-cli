package k3s

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func server() *fakeHost {
	return &fakeHost{rules: [][2]string{
		{"uname -s", "Linux\nx86_64\nUbuntu 24.04 LTS\n4\n7.7Gi\n60G\nhub\n"},
		{"/var/lib/rancher/k3s/server/node-token' ]", "yes\n"},
		{"cat '/var/lib/rancher/k3s/server/node-token'", "K10secret::server:abc\n"},
		{"k3s --version", "k3s version v1.33.1+k3s1 (abcdef)\n"},
		{"k3s kubectl get node", "True"},
		{"hostname", "Hub\n"},
	}}
}

func agent() *fakeHost {
	return &fakeHost{rules: [][2]string{
		{"uname -s", "Linux\naarch64\nDebian 13\n2\n3.8Gi\n30G\nworker-1\n"},
		{"systemctl is-active k3s-agent", "inactive\n"},
		{"sha256sum", "abc  /var/tmp/rmia-k3s-install.sh\n"},
		{"hostname", "worker-1\n"},
	}}
}

func join(t *testing.T, s, a *fakeHost, labels ...string) (string, error) {
	t.Helper()
	return Joiner{Server: s, Agent: a, Log: io.Discard, Poll: time.Millisecond}.Join(context.Background(), JoinOptions{
		ServerAddress: "198.51.100.7", AgentAddress: "198.51.100.8", NodeLabels: labels, Wait: time.Second,
	})
}

func TestJoinInstallsTheAgentWithTheTokenOnItsInput(t *testing.T) {
	s, a := server(), agent()
	node, err := join(t, s, a, "rmia.io/role=worker")
	if err != nil {
		t.Fatal(err)
	}
	if node != "worker-1" {
		t.Fatalf("node = %q", node)
	}
	i, in := a.ran("K3S_TOKEN=\"$(cat)\"")
	if i < 0 || in != "K10secret::server:abc" {
		t.Fatalf("agent install = %d, stdin %q\n%s", i, in, strings.Join(a.commands, "\n"))
	}
	cmd := a.commands[i]
	for _, want := range []string{"K3S_URL='https://198.51.100.7:6443'", "INSTALL_K3S_VERSION='v1.33.1+k3s1'", "agent --node-external-ip '198.51.100.8'", "--node-label 'rmia.io/role=worker'"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("install command lacks %s: %s", want, cmd)
		}
	}
	if strings.Contains(cmd, "K10secret") {
		t.Fatal("the token is on the command line")
	}
}

func TestJoinOpensThePortsBothWaysBeforeTryingTheAPI(t *testing.T) {
	s, a := server(), agent()
	if _, err := join(t, s, a); err != nil {
		t.Fatal(err)
	}
	_, serverRules := s.ran("sh -s")
	for _, want := range []string{"from '198.51.100.8' to any port 6443 proto tcp", "port 10250 proto tcp", "port 51820:51821 proto udp"} {
		if !strings.Contains(serverRules, want) {
			t.Errorf("server rules lack %s: %s", want, serverRules)
		}
	}
	agentRulesAt, agentRules := a.ran("sh -s")
	if strings.Contains(agentRules, "6443") || !strings.Contains(agentRules, "from '198.51.100.7' to any port 10250") {
		t.Errorf("agent rules = %s", agentRules)
	}
	curlAt, _ := a.ran("curl -sfk -o /dev/null --max-time 6 'https://198.51.100.7:6443/cacerts'")
	if curlAt < agentRulesAt {
		t.Fatal("the API was tried before the ports were open")
	}
}

func TestJoinTurnsWireGuardOnOnceAndRestartsTheServer(t *testing.T) {
	s, a := server(), agent()
	if _, err := join(t, s, a); err != nil {
		t.Fatal(err)
	}
	_, dropIn := s.ran("10-nodes.yaml.rmia-tmp")
	if dropIn != "node-external-ip: 198.51.100.7\nflannel-backend: wireguard-native\nflannel-external-ip: true\n" {
		t.Fatalf("drop-in = %q", dropIn)
	}
	if i, _ := s.ran("systemctl restart k3s"); i < 0 {
		t.Fatal("k3s not restarted")
	}

	s, a = server(), agent()
	s.rules = append([][2]string{{"cat '/etc/rancher/k3s/config.yaml.d/10-nodes.yaml'", dropIn}}, s.rules...)
	if _, err := join(t, s, a); err != nil {
		t.Fatal(err)
	}
	if i, _ := s.ran("systemctl restart k3s"); i >= 0 {
		t.Fatal("k3s restarted although WireGuard was on")
	}
}

func TestJoinKeepsARunningAgentAndSetsItsLabels(t *testing.T) {
	s, a := server(), agent()
	a.rules = append([][2]string{{"systemctl is-active k3s-agent", "active\n"}}, a.rules...)
	if _, err := join(t, s, a, "zone=b"); err != nil {
		t.Fatal(err)
	}
	if i, _ := a.ran("K3S_TOKEN"); i >= 0 {
		t.Fatal("the running agent was installed again")
	}
	if i, _ := s.ran("k3s kubectl label node 'worker-1' --overwrite 'zone=b'"); i < 0 {
		t.Fatalf("labels not set:\n%s", strings.Join(s.commands, "\n"))
	}
}

func TestJoinRefusesTwoHostsOfTheSameName(t *testing.T) {
	a := agent()
	a.rules[3] = [2]string{"hostname", "HUB\n"}
	_, err := join(t, server(), a)
	if err == nil || !strings.Contains(err.Error(), "both named hub") {
		t.Fatalf("err = %v", err)
	}
}

func TestJoinNeedsWireGuardOnBothHosts(t *testing.T) {
	a := agent()
	a.fail = "modprobe wireguard"
	_, err := join(t, server(), a)
	if err == nil || !strings.Contains(err.Error(), "new node: the WireGuard kernel module") {
		t.Fatalf("err = %v", err)
	}
	if i, _ := a.ran("K3S_TOKEN"); i >= 0 {
		t.Fatal("the agent was installed without WireGuard")
	}
}

func TestJoinRefusesAServerWithoutK3s(t *testing.T) {
	s := server()
	s.rules[1] = [2]string{"/var/lib/rancher/k3s/server/node-token' ]", "no\n"}
	_, err := join(t, s, agent())
	if err == nil || !strings.Contains(err.Error(), "rmia remote cluster init") {
		t.Fatalf("err = %v", err)
	}
}
