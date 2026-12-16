package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/platform"
)

type fakeAddons struct{ got platform.AddonRequest }

func (f *fakeAddons) SetClusterAddon(_ context.Context, r platform.AddonRequest) (platform.AddonState, error) {
	f.got = r
	return platform.AddonState{Addon: r.Addon, Cluster: r.Cluster, Enabled: r.Enabled, Changed: true}, nil
}

func runAddon(t *testing.T, addons *fakeAddons, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &out, Home: t.TempDir(), Context: &memContext{},
		Addons: func() (AddonSwitch, error) { return addons, nil },
	})
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestEnableAnAddonForAClusterOfABusinessUnit(t *testing.T) {
	addons := &fakeAddons{}
	out, err := runAddon(t, addons, "cluster", "enable", "otel", "--cluster", "paris-1", "--business-unit", "bu-1")
	if err != nil {
		t.Fatal(err)
	}
	want := platform.AddonRequest{Addon: "otel", Cluster: "paris-1", Enabled: true, BusinessUnit: "bu-1"}
	if addons.got != want {
		t.Fatalf("request = %+v", addons.got)
	}
	if !strings.Contains(out, "otel is now on for paris-1") {
		t.Fatalf("out = %s", out)
	}
}

func TestDisableAnAddonForAClusterOfAnOrganization(t *testing.T) {
	addons := &fakeAddons{}
	if _, err := runAddon(t, addons, "cluster", "disable", "otel", "--cluster", "paris-1", "--org", "org-1"); err != nil {
		t.Fatal(err)
	}
	if addons.got.Enabled || addons.got.Org != "org-1" {
		t.Fatalf("request = %+v", addons.got)
	}
}

func TestEnableNeedsAnOwnerAndACluster(t *testing.T) {
	if _, err := runAddon(t, &fakeAddons{}, "cluster", "enable", "otel", "--cluster", "c"); err == nil {
		t.Fatal("no owner accepted")
	}
	if _, err := runAddon(t, &fakeAddons{}, "cluster", "enable", "otel", "--org", "o"); err == nil {
		t.Fatal("no cluster accepted")
	}
}
