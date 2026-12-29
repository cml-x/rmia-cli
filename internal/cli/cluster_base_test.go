package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/platform"
)

type baseAPI struct {
	PlatformAPI
	answer             platform.ClusterBase
	method, path, unit string
}

func (f *baseAPI) Call(_ context.Context, method, path, businessUnit string, _, out any) error {
	f.method, f.path, f.unit = method, path, businessUnit
	raw, _ := json.Marshal(f.answer)
	return json.Unmarshal(raw, out)
}

func runBase(t *testing.T, api *baseAPI, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &out, Home: t.TempDir(), Context: &memContext{},
		API: func() (PlatformAPI, error) { return api, nil },
	})
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestClusterStatusTellsWhyTheBaseFailed(t *testing.T) {
	api := &baseAPI{answer: platform.ClusterBase{State: "failed", Message: "Failed: cluster unreachable", Elements: map[string]string{"flux": "installing"}}}
	out := runBase(t, api, "cluster", "status", "paris-1", "--business-unit", "bu-1")
	if api.method != "GET" || api.path != "/cloud/v1/clusters/paris-1/base" || api.unit != "bu-1" {
		t.Fatalf("%s %s for %q", api.method, api.path, api.unit)
	}
	for _, want := range []string{"failed (red)", "Failed: cluster unreachable", "installing (orange)"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestClusterStatusWithoutABaseSaysHowToInstallIt(t *testing.T) {
	out := runBase(t, &baseAPI{answer: platform.ClusterBase{State: "none"}}, "cluster", "status", "paris-1", "--org", "org-1")
	if !strings.Contains(out, "rmia cluster upgrade paris-1") {
		t.Fatal(out)
	}
}

func TestClusterUpgradeOfAnOrganization(t *testing.T) {
	api := &baseAPI{answer: platform.ClusterBase{State: "installing"}}
	runBase(t, api, "cluster", "upgrade", "paris-1", "--org", "org-1")
	if api.method != "POST" || api.path != "/cloud/v1/clusters/paris-1/base?org=org-1" || api.unit != "" {
		t.Fatalf("%s %s for %q", api.method, api.path, api.unit)
	}
}

func TestClusterCreateTellsTheStateOfTheBase(t *testing.T) {
	registry := &fakeRegistry{base: &platform.ClusterBase{State: "failed", Message: "definition not found"}}
	out, err := run(t, registry, "cluster", "create", "--name", "paris-1", "--kubeconfig", kubeconfigPath(t), "--endpoint", "https://203.0.113.10:6443", "--business-unit", "bu-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Cluster paris-1 registered") || !strings.Contains(out, "definition not found") {
		t.Fatal(out)
	}
}

func TestClusterStatusTellsWhetherTheConfigurationsCanBeRead(t *testing.T) {
	for state, want := range map[string]string{"ready": "configurations: ready (green)", "none": "rmia cluster upgrade paris-1", "failed": "ECONNREFUSED"} {
		access := &platform.VaultAccess{State: state}
		if state == "failed" {
			access.Message = "The cluster did not give its public keys: ECONNREFUSED"
		}
		out := runBase(t, &baseAPI{answer: platform.ClusterBase{State: "ready", VaultAccess: access}}, "cluster", "status", "paris-1", "--business-unit", "bu-1")
		if !strings.Contains(out, want) {
			t.Errorf("%s: no %q in:\n%s", state, want, out)
		}
	}
	out := runBase(t, &baseAPI{answer: platform.ClusterBase{State: "ready", VaultAccess: &platform.VaultAccess{State: "off"}}}, "cluster", "status", "paris-1", "--business-unit", "bu-1")
	if strings.Contains(out, "configurations") {
		t.Fatal(out)
	}
}

func TestClusterStatusTellsWhoOpensTheConnection(t *testing.T) {
	out := runBase(t, &baseAPI{answer: platform.ClusterBase{State: "ready", Connection: "tunnel"}}, "cluster", "status", "paris-1", "--business-unit", "bu-1")
	if !strings.Contains(out, "Connection: tunnel (the cluster connects to the platform)") {
		t.Errorf("no connection in:\n%s", out)
	}
	out = runBase(t, &baseAPI{answer: platform.ClusterBase{State: "ready"}}, "cluster", "status", "paris-1", "--business-unit", "bu-1")
	if strings.Contains(out, "Connection") {
		t.Errorf("a connection the platform did not tell in:\n%s", out)
	}
}
