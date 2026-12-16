package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/remote"
)

type recordingSession struct {
	target   *remote.Target
	commands *[]string
}

func (s recordingSession) Run(_ context.Context, command string, _ io.Reader) ([]byte, error) {
	*s.commands = append(*s.commands, command)
	return []byte("NAME   STATUS\nk3s-1  Ready\n"), nil
}

func (s recordingSession) Close() error { return nil }

type recordingDialer struct {
	target   remote.Target
	commands []string
}

func (d *recordingDialer) Dial(_ context.Context, t remote.Target) (remote.Session, error) {
	d.target = t
	return recordingSession{target: &d.target, commands: &d.commands}, nil
}

type memFile[T any] struct{ v T }

func (m *memFile[T]) Load() (T, error) { return m.v, nil }

func (m *memFile[T]) Update(_ context.Context, change func(*T)) (T, error) {
	change(&m.v)
	return m.v, nil
}

func runRemote(t *testing.T, servers *memFile[config.Remote], dialer *recordingDialer, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &out, Home: t.TempDir(), Context: &memContext{}, Dialer: dialer, RemoteFile: servers})
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func knownServers() *memFile[config.Remote] {
	servers := &memFile[config.Remote]{}
	servers.v.Record(config.RemoteServer{Host: "203.0.113.10", User: "ubuntu", Role: "k3s server"})
	servers.v.Record(config.RemoteServer{Host: "198.51.100.20", User: "admin", SSHKey: "/keys/lyon.pem", Role: "k3s server"})
	servers.v.Current = "203.0.113.10"
	return servers
}

func TestRemoteKubectlRunsOnTheCurrentServer(t *testing.T) {
	dialer := &recordingDialer{}
	out, err := runRemote(t, knownServers(), dialer, "remote", "kubectl", "get", "configmap", "-n", "kube-system")
	if err != nil {
		t.Fatal(err)
	}
	if dialer.target.Host != "203.0.113.10" || dialer.target.User != "ubuntu" {
		t.Fatalf("target = %+v", dialer.target)
	}
	want := "sudo -n sh -c 'k3s kubectl '\"'\"'get'\"'\"' '\"'\"'configmap'\"'\"' '\"'\"'-n'\"'\"' '\"'\"'kube-system'\"'\"''"
	if len(dialer.commands) != 1 || dialer.commands[0] != want {
		t.Fatalf("commands = %q", dialer.commands)
	}
	if !strings.Contains(out, "On ubuntu@203.0.113.10") || !strings.Contains(out, "k3s-1  Ready") {
		t.Fatalf("out = %s", out)
	}
}

func TestRemoteKubectlOnAnotherServerKeepsTheCurrentOne(t *testing.T) {
	ctx := knownServers()
	dialer := &recordingDialer{}
	if _, err := runRemote(t, ctx, dialer, "remote", "kubectl", "--host", "198.51.100.20", "get", "node"); err != nil {
		t.Fatal(err)
	}
	if dialer.target.Host != "198.51.100.20" || dialer.target.User != "admin" || dialer.target.KeyPath != "/keys/lyon.pem" {
		t.Fatalf("target = %+v", dialer.target)
	}
	if ctx.v.Current != "203.0.113.10" {
		t.Fatalf("current = %s", ctx.v.Current)
	}
}

func TestRemoteCommandsWithoutACurrentServer(t *testing.T) {
	dialer := &recordingDialer{}
	_, err := runRemote(t, &memFile[config.Remote]{}, dialer, "remote", "kubectl", "get", "node")
	if err == nil || !strings.Contains(err.Error(), "rmia remote cluster init") || len(dialer.commands) != 0 {
		t.Fatalf("no server: err = %v", err)
	}
	ctx := knownServers()
	ctx.v.Current = ""
	_, err = runRemote(t, ctx, dialer, "remote", "kubectl", "get", "node")
	if err == nil || !strings.Contains(err.Error(), "rmia remote use <host>") || !strings.Contains(err.Error(), "198.51.100.20") {
		t.Fatalf("no current server: err = %v", err)
	}
	_, err = runRemote(t, ctx, dialer, "remote", "kubectl", "--host", "192.0.2.9", "get", "node")
	if err == nil || !strings.Contains(err.Error(), "--user") {
		t.Fatalf("unknown host: err = %v", err)
	}
}

func TestRemoteUseAndList(t *testing.T) {
	ctx := knownServers()
	if _, err := runRemote(t, ctx, &recordingDialer{}, "remote", "use", "192.0.2.9"); err == nil || !strings.Contains(err.Error(), "--user") {
		t.Fatalf("unknown host without --user: %v", err)
	}
	if _, err := runRemote(t, ctx, &recordingDialer{}, "remote", "use", "198.51.100.20"); err != nil {
		t.Fatal(err)
	}
	if known, _ := ctx.v.Of("198.51.100.20"); ctx.v.Current != "198.51.100.20" || known.SSHKey != "/keys/lyon.pem" || known.Role != "k3s server" {
		t.Fatalf("current = %s, known = %+v", ctx.v.Current, known)
	}
	if _, err := runRemote(t, ctx, &recordingDialer{}, "remote", "use", "192.0.2.9", "--user", "root"); err != nil {
		t.Fatal(err)
	}
	out, err := runRemote(t, ctx, &recordingDialer{}, "remote", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"203.0.113.10", "198.51.100.20", "/keys/lyon.pem", "*  192.0.2.9"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q missing in:\n%s", want, out)
		}
	}
}
