package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/remote"
)

const kubeconfigFile = `apiVersion: v1
kind: Config
clusters:
- cluster: {server: "https://127.0.0.1:6443", certificate-authority-data: Q0E=}
  name: default
contexts:
- context: {cluster: default, user: default}
  name: default
current-context: default
users:
- name: default
  user: {token: abc}
`

type fakeRegistry struct {
	got  platform.ClusterRequest
	base *platform.ClusterBase
}

func (f *fakeRegistry) RegisterCluster(_ context.Context, r platform.ClusterRequest) (platform.Cluster, error) {
	f.got = r
	return platform.Cluster{Name: r.Name, Labels: map[string]string{"rmia.io/org": "org-1"}, Base: f.base}, nil
}

type noDialer struct{}

func (noDialer) Dial(context.Context, remote.Target) (remote.Session, error) {
	return nil, errors.New("no SSH in this test")
}

func run(t *testing.T, registry *fakeRegistry, args ...string) (string, error) {
	t.Helper()
	return runIn(t, t.TempDir(), registry, args...)
}

func runIn(t *testing.T, home string, registry *fakeRegistry, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &out, Home: home, Context: &memContext{},
		Dialer:   noDialer{},
		Clusters: func() (ClusterRegistry, error) { return registry, nil },
	})
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func kubeconfigPath(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "k3s.yaml")
	if err := os.WriteFile(path, []byte(kubeconfigFile), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCreateClusterForAnOrganization(t *testing.T) {
	registry := &fakeRegistry{}
	out, err := run(t, registry, "cluster", "create", "--name", "paris-1", "--org", "org-1",
		"--kubeconfig", kubeconfigPath(t), "--endpoint", "198.51.100.7")
	if err != nil {
		t.Fatal(err)
	}
	if registry.got.Org != "org-1" || registry.got.BusinessUnit != "" || registry.got.Name != "paris-1" {
		t.Fatalf("request = %+v", registry.got)
	}
	if !strings.Contains(registry.got.KubeConfig, "server: https://198.51.100.7:6443") {
		t.Fatalf("kubeconfig = %s", registry.got.KubeConfig)
	}
	if !strings.Contains(out, "label     rmia.io/org=org-1") {
		t.Fatalf("out = %s", out)
	}
}

func TestCreateClusterNeedsAnOwner(t *testing.T) {
	_, err := run(t, &fakeRegistry{}, "cluster", "create", "--name", "c", "--kubeconfig", kubeconfigPath(t))
	if err == nil || !strings.Contains(err.Error(), "rmia set-bu") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateClusterTakesOneOwnerOnly(t *testing.T) {
	_, err := run(t, &fakeRegistry{}, "cluster", "create", "--name", "c", "--org", "o", "--business-unit", "b", "--kubeconfig", kubeconfigPath(t))
	if err == nil || !strings.Contains(err.Error(), "none of the others can be") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateClusterNeedsAnEndpointForALoopbackKubeconfig(t *testing.T) {
	registry := &fakeRegistry{}
	_, err := run(t, registry, "cluster", "create", "--name", "c", "--business-unit", "bu-1", "--kubeconfig", kubeconfigPath(t))
	if err == nil || !strings.Contains(err.Error(), "--endpoint") || registry.got.Name != "" {
		t.Fatalf("err = %v, request = %+v", err, registry.got)
	}
}

func TestClusterDeleteAsksForConfirmation(t *testing.T) {
	api := &fakeAPI{}
	_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "cluster", "delete", "paris-1")
	if err == nil || !strings.Contains(err.Error(), "--yes") || len(api.calls) != 0 {
		t.Fatalf("err = %v, calls = %v", err, api.calls)
	}
}

func TestClusterDeleteRemovesTheCluster(t *testing.T) {
	api := &fakeAPI{}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "cluster", "delete", "paris-1", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if call := api.last("DELETE"); call.path != "/cloud/v1/clusters/paris-1" {
		t.Fatalf("calls = %v", api.calls)
	}
	if !strings.Contains(out, "Cluster paris-1 deleted") {
		t.Fatalf("out = %s", out)
	}
}

func TestClusterCreateTakesTheKubeconfigOnly(t *testing.T) {
	registry := &fakeRegistry{}
	if _, err := run(t, registry, "cluster", "create", "--name", "c", "--business-unit", "bu-1"); err == nil || !strings.Contains(err.Error(), "kubeconfig") {
		t.Fatalf("without --kubeconfig: err = %v", err)
	}
	if _, err := run(t, registry, "cluster", "create", "--name", "c", "--business-unit", "bu-1", "--host", "203.0.113.10", "--user", "ubuntu"); err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Fatalf("--host: err = %v", err)
	}
	if registry.got.Name != "" {
		t.Fatalf("registered: %+v", registry.got)
	}
}
