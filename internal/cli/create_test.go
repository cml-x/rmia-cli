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

type fakeRegistry struct{ got platform.ClusterRequest }

func (f *fakeRegistry) RegisterCluster(_ context.Context, r platform.ClusterRequest) (platform.Cluster, error) {
	f.got = r
	return platform.Cluster{Name: r.Name, Labels: map[string]string{"rmia.io/org": "org-1"}}, nil
}

type noDialer struct{}

func (noDialer) Dial(context.Context, remote.Target) (remote.Session, error) {
	return nil, errors.New("no SSH in this test")
}

func run(t *testing.T, registry *fakeRegistry, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &out, Home: t.TempDir(), Getenv: func(string) string { return "" },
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
	out, err := run(t, registry, "create", "cluster", "--name", "paris-1", "--org", "org-1",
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
	_, err := run(t, &fakeRegistry{}, "create", "cluster", "--name", "c", "--kubeconfig", kubeconfigPath(t))
	if err == nil || !strings.Contains(err.Error(), "org business-unit") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateClusterTakesOneOwnerOnly(t *testing.T) {
	_, err := run(t, &fakeRegistry{}, "create", "cluster", "--name", "c", "--org", "o", "--business-unit", "b", "--kubeconfig", kubeconfigPath(t))
	if err == nil || !strings.Contains(err.Error(), "none of the others can be") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateClusterNeedsAnEndpointForALoopbackKubeconfig(t *testing.T) {
	registry := &fakeRegistry{}
	_, err := run(t, registry, "create", "cluster", "--name", "c", "--business-unit", "bu-1", "--kubeconfig", kubeconfigPath(t))
	if err == nil || !strings.Contains(err.Error(), "--endpoint") || registry.got.Name != "" {
		t.Fatalf("err = %v, request = %+v", err, registry.got)
	}
}
