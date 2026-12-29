package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cml-x/rmia-cli/internal/clusteragent"
	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/remote"
)

type joinCall struct {
	method, path, unit string
	body               map[string]string
}

// joinAPI answers as the platform does: the join, then one state per call of accept.
type joinAPI struct {
	PlatformAPI
	calls  []joinCall
	states []string
}

func (f *joinAPI) Call(_ context.Context, method, path, businessUnit string, in, out any) error {
	c := joinCall{method: method, path: path, unit: businessUnit, body: map[string]string{}}
	if in != nil {
		raw, _ := json.Marshal(in)
		_ = json.Unmarshal(raw, &c.body)
	}
	f.calls = append(f.calls, c)
	answer := `{}`
	switch {
	case path == "/cloud/v1/clusters/join":
		answer = `{"name":"paris-1","registrationAddress":"join.example.com:443","caData":"Q0E=","token":"registration-token","expireTime":"2027-01-01T00:00:00Z","agentVersion":"1.4.0","accountNamespace":"kube-system","accountName":"kubevela-hub"}`
	case strings.HasSuffix(strings.Split(path, "?")[0], "/accept"):
		state := f.states[0]
		if len(f.states) > 1 {
			f.states = f.states[1:]
		}
		if state == "ready" {
			answer = `{"name":"paris-1","state":"ready","connection":"tunnel","labels":{"rmia.io/connection":"tunnel"},"base":{"state":"installing"},"vaultAccess":{"state":"ready"}}`
		} else {
			answer = fmt.Sprintf(`{"state":%q,"message":"step %s"}`, state, state)
		}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(answer), out)
}

func (f *joinAPI) accepts() []joinCall {
	var calls []joinCall
	for _, c := range f.calls {
		if strings.Contains(c.path, "/accept") {
			calls = append(calls, c)
		}
	}
	return calls
}

type fakeInstaller struct {
	first, second []clusteragent.Object
	tokens        int
	fail          error
}

func (f *fakeInstaller) Install(_ context.Context, first, second []clusteragent.Object) error {
	f.first, f.second = first, second
	return f.fail
}

func (f *fakeInstaller) Token(_ context.Context, namespace, name string, seconds int) (string, error) {
	f.tokens++
	return fmt.Sprintf("%s.%s.%d", namespace, name, seconds), nil
}

func runJoin(t *testing.T, api *joinAPI, installer *fakeInstaller, args ...string) (string, error) {
	t.Helper()
	joinPollEvery = time.Millisecond
	var out bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &out, Home: t.TempDir(), Context: &memContext{}, Dialer: noDialer{},
		API:              func() (PlatformAPI, error) { return api, nil },
		ClusterInstaller: func([]byte) (clusteragent.Installer, error) { return installer, nil },
	})
	root.SetArgs(append([]string{"cluster", "join"}, args...))
	err := root.Execute()
	return out.String(), err
}

func TestClusterJoinInstallsTheAgentAndFollowsTheJoinUntilItIsReady(t *testing.T) {
	api := &joinAPI{states: []string{"registering", "registering", "connecting", "ready"}}
	installer := &fakeInstaller{}

	out, err := runJoin(t, api, installer, "--name", "paris-1", "--alias", "Paris 1", "--kubeconfig", kubeconfigPath(t), "--business-unit", "bu-1")
	if err != nil {
		t.Fatal(err, out)
	}

	open := api.calls[0]
	if open.method != "POST" || open.path != "/cloud/v1/clusters/join" || open.unit != "bu-1" || open.body["name"] != "paris-1" || open.body["alias"] != "Paris 1" {
		t.Fatalf("open %+v", open)
	}
	if _, sent := open.body["kubeConfig"]; sent || len(open.body) != 2 {
		t.Fatalf("the join sends more than the name and the alias: %v", open.body)
	}
	if len(installer.second) != 1 || installer.second[0]["spec"].(map[string]any)["clusterName"] != "paris-1" {
		t.Fatalf("installed %v", installer.second)
	}
	accepts := api.accepts()
	if len(accepts) != 4 || installer.tokens != 1 {
		t.Fatalf("%d calls of accept, %d tokens", len(accepts), installer.tokens)
	}
	for _, c := range accepts {
		if c.path != "/cloud/v1/clusters/join/paris-1/accept" || c.unit != "bu-1" || c.body["token"] != "kube-system.kubevela-hub.600" {
			t.Fatalf("accept %+v", c)
		}
	}
	for _, want := range []string{"Join of paris-1 opened", "Agent 1.4.0 installed", "registering: step registering", "connecting: step connecting", "Cluster paris-1 registered", "rmia.io/connection=tunnel"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Count(out, "registering: ") != 1 {
		t.Errorf("a state is told once:\n%s", out)
	}
	if strings.Contains(out, "registration-token") || strings.Contains(out, "kube-system.kubevela-hub.600") {
		t.Fatalf("a token is printed:\n%s", out)
	}
}

func TestClusterJoinForAnOrganization(t *testing.T) {
	api := &joinAPI{states: []string{"ready"}}
	if out, err := runJoin(t, api, &fakeInstaller{}, "--name", "paris-1", "--kubeconfig", kubeconfigPath(t), "--org", "org-1"); err != nil {
		t.Fatal(err, out)
	}
	if api.calls[0].body["org"] != "org-1" || api.calls[0].unit != "" || api.accepts()[0].body["org"] != "org-1" {
		t.Fatalf("calls %+v", api.calls)
	}
}

func TestClusterJoinThatDoesNotEndLeavesTheJoinOpenAndSaysHowToGoOn(t *testing.T) {
	api := &joinAPI{states: []string{"registering"}}
	_, err := runJoin(t, api, &fakeInstaller{}, "--name", "paris-1", "--kubeconfig", kubeconfigPath(t), "--business-unit", "bu-1", "--timeout", "5ms")
	if err == nil || !strings.Contains(err.Error(), "The join stays open") || !strings.Contains(err.Error(), "--cancel") {
		t.Fatalf("got %v", err)
	}
	for _, c := range api.calls {
		if c.method == "DELETE" {
			t.Fatal("the join was given up")
		}
	}
}

func TestClusterJoinStopsWhenTheAgentCannotBeInstalled(t *testing.T) {
	api := &joinAPI{states: []string{"ready"}}
	_, err := runJoin(t, api, &fakeInstaller{fail: errors.New("forbidden")}, "--name", "paris-1", "--kubeconfig", kubeconfigPath(t), "--business-unit", "bu-1")
	if err == nil || !strings.Contains(err.Error(), "forbidden") || len(api.accepts()) != 0 {
		t.Fatalf("got %v after %d calls of accept", err, len(api.accepts()))
	}
}

func TestClusterJoinCancel(t *testing.T) {
	api := &joinAPI{}
	installer := &fakeInstaller{}
	out, err := runJoin(t, api, installer, "--name", "paris-1", "--cancel", "--org", "org-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(api.calls) != 1 || api.calls[0].method != "DELETE" || api.calls[0].path != "/cloud/v1/clusters/join/paris-1?org=org-1" {
		t.Fatalf("calls %+v", api.calls)
	}
	if installer.first != nil || !strings.Contains(out, "given up") {
		t.Fatal(out)
	}
}

type joinSession struct{ commands *[]string }

func (s joinSession) Run(_ context.Context, command string, _ io.Reader) ([]byte, error) {
	*s.commands = append(*s.commands, command)
	if strings.Contains(command, "create token") {
		return []byte("a.b.c\n"), nil
	}
	return nil, nil
}

func (joinSession) Close() error { return nil }

type joinDialer struct {
	target   remote.Target
	commands []string
}

func (d *joinDialer) Dial(_ context.Context, t remote.Target) (remote.Session, error) {
	d.target = t
	return joinSession{&d.commands}, nil
}

type memRemote struct{ r config.Remote }

func (m *memRemote) Load() (config.Remote, error) { return m.r, nil }
func (m *memRemote) Update(_ context.Context, change func(*config.Remote)) (config.Remote, error) {
	change(&m.r)
	return m.r, nil
}

func TestClusterJoinOverSSHActsOnTheCurrentServerThroughSudo(t *testing.T) {
	joinPollEvery = time.Millisecond
	api := &joinAPI{states: []string{"ready"}}
	dialer := &joinDialer{}
	var out bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &out, Home: t.TempDir(), Context: &memContext{}, Dialer: dialer,
		API:        func() (PlatformAPI, error) { return api, nil },
		RemoteFile: &memRemote{config.Remote{Current: "203.0.113.10", Servers: []config.RemoteServer{{Host: "203.0.113.10", User: "admin"}}}},
	})
	root.SetArgs([]string{"cluster", "join", "--name", "paris-1", "--business-unit", "bu-1"})
	if err := root.Execute(); err != nil {
		t.Fatal(err, out.String())
	}
	if dialer.target.Host != "203.0.113.10" || dialer.target.User != "admin" {
		t.Fatalf("target %+v", dialer.target)
	}
	if len(dialer.commands) != 4 {
		t.Fatalf("commands %v", dialer.commands)
	}
	for _, command := range dialer.commands {
		if !strings.HasPrefix(command, "sudo -n sh -c ") || !strings.Contains(command, "k3s kubectl ") {
			t.Fatalf("command %s", command)
		}
	}
	if api.accepts()[0].body["token"] != "a.b.c" {
		t.Fatalf("accept %+v", api.accepts()[0])
	}
}

func TestClusterMarkTellsAClosedTunnelFromAnUnknownState(t *testing.T) {
	for status, want := range map[string]string{"Healthy": "green", "Unreachable": "red", "Unhealthy": "gray", "": "gray"} {
		if signal, _ := clusterMark(clusterEntry{Status: status}); signal != want {
			t.Errorf("status %q: %s, want %s", status, signal, want)
		}
	}
}

func TestClusterListTellsHowEachClusterIsConnected(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/clusters?page=0&pageSize=100": `{"clusters":[
		{"name":"paris-1","status":"Healthy","connection":"tunnel"},
		{"name":"lyon-1","status":"Healthy","connection":"direct"},
		{"name":"old-1","status":"Healthy"}]}`}}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "cluster", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CONNECTION", "tunnel", "direct"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}
