package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/auth"
	"github.com/cml-x/rmia-cli/internal/config"
)

type memContext struct{ c config.Context }

func (m *memContext) Load() (config.Context, error) {
	if m.c.PlatformURL == "" {
		return config.ForRegion("", "")
	}
	return m.c, nil
}

func (m *memContext) Save(c config.Context) error { m.c = c; return nil }

type memCreds struct{ c auth.Credentials }

func (m *memCreds) Load() (auth.Credentials, error) { return m.c, nil }
func (m *memCreds) Save(c auth.Credentials) error   { m.c = c; return nil }
func (m *memCreds) Delete() error                   { m.c = auth.Credentials{}; return nil }

type fakeLogin struct {
	got    config.Profile
	claims map[string]any
}

func (f *fakeLogin) Login(_ context.Context, p config.Profile) (auth.Credentials, error) {
	f.got = p
	payload, _ := json.Marshal(f.claims)
	return auth.Credentials{AccessToken: "at", IDToken: "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".s"}, nil
}

type fakeUnits []config.Named

func (f fakeUnits) BusinessUnits(context.Context) ([]config.Named, error) { return f, nil }

func runWith(t *testing.T, d Deps, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	d.Out, d.Err, d.Home = &out, &out, t.TempDir()
	root := NewRootCommand(d)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestLoginUsesTheRegionAndRecordsTheOrganization(t *testing.T) {
	eu, _ := config.ForRegion("eu", "eu-client")
	ctx := &memContext{c: eu}
	ctx.c.Org = &config.Named{ID: "org-old"}
	ctx.c.BusinessUnit = &config.Named{ID: "bu-old"}
	login := &fakeLogin{claims: map[string]any{
		"email": "ops@example.com", "urn:zitadel:iam:user:resourceowner:id": "org-1", "urn:zitadel:iam:user:resourceowner:name": "Acme",
	}}
	browser := 0
	out, err := runWith(t, Deps{
		Context: ctx, Credentials: &memCreds{},
		BrowserAuth: func(port int) Authenticator { browser++; return login },
	}, "login")
	if err != nil {
		t.Fatal(err)
	}
	if browser != 1 || login.got.Issuer != "https://eu.auth.rmia.io" || login.got.ClientID != "eu-client" {
		t.Fatalf("browser = %d, profile = %+v", browser, login.got)
	}
	if ctx.c.Org.ID != "org-1" || ctx.c.Org.Name != "Acme" || ctx.c.BusinessUnit != nil {
		t.Fatalf("context = %+v", ctx.c)
	}
	for _, want := range []string{"ops@example.com", "eu (https://eu.platform.rmia.io)", "Acme (org-1)", "rmia set-bu"} {
		if !strings.Contains(out, want) {
			t.Errorf("whoami lacks %q:\n%s", want, out)
		}
	}
}

func TestLoginWithoutBrowserUsesTheDeviceCode(t *testing.T) {
	login := &fakeLogin{}
	_, err := runWith(t, Deps{
		Context: &memContext{}, Credentials: &memCreds{}, DeviceAuth: login,
		BrowserAuth: func(int) Authenticator { t.Fatal("browser used"); return nil },
	}, "login", "--no-browser")
	if err != nil || login.got.ClientID != "402182236742353178" || login.got.Issuer != "https://auth.rmia.io" {
		t.Fatalf("profile = %+v, %v", login.got, err)
	}
}

func TestSetBUByNameThenCommandsUseIt(t *testing.T) {
	ctx := &memContext{}
	c, _ := ctx.Load()
	c.Org = &config.Named{ID: "org-1"}
	ctx.c = c
	units := fakeUnits{{ID: "111", Name: "Payments"}, {ID: "222", Name: "Logistics"}}
	d := Deps{Context: ctx, BusinessUnits: func() (BusinessUnitLister, error) { return units, nil }}
	if _, err := runWith(t, d, "set-bu", "logistics"); err != nil {
		t.Fatal(err)
	}
	if ctx.c.BusinessUnit.ID != "222" {
		t.Fatalf("business unit = %+v", ctx.c.BusinessUnit)
	}

	addons := &fakeAddons{}
	d.Addons = func() (AddonSwitch, error) { return addons, nil }
	if _, err := runWith(t, d, "enable", "otel", "--cluster", "c1"); err != nil {
		t.Fatal(err)
	}
	if addons.got.BusinessUnit != "222" {
		t.Fatalf("request = %+v", addons.got)
	}
	if _, err := runWith(t, d, "enable", "otel", "--cluster", "c1", "--org", "org-1"); err != nil {
		t.Fatal(err)
	}
	if addons.got.BusinessUnit != "" || addons.got.Org != "org-1" {
		t.Fatalf("the flag did not override: %+v", addons.got)
	}
}

func TestSetBURefusesAnUnknownBusinessUnit(t *testing.T) {
	ctx := &memContext{}
	c, _ := ctx.Load()
	c.Org = &config.Named{ID: "org-1"}
	ctx.c = c
	_, err := runWith(t, Deps{Context: ctx, BusinessUnits: func() (BusinessUnitLister, error) {
		return fakeUnits{{ID: "111", Name: "Payments"}}, nil
	}}, "set-bu", "hr")
	if err == nil || !strings.Contains(err.Error(), "Payments (111)") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigInitKeepsTheOrganizationOfTheSameRegion(t *testing.T) {
	eu, _ := config.ForRegion("eu", "eu-client")
	eu.Org = &config.Named{ID: "org-1"}
	ctx := &memContext{c: eu}
	if _, err := runWith(t, Deps{Context: ctx}, "config", "init", "--region", "eu", "--client-id", "eu-client"); err != nil {
		t.Fatal(err)
	}
	if ctx.c.Org == nil {
		t.Fatal("organization lost")
	}
	if _, err := runWith(t, Deps{Context: ctx}, "config", "init"); err != nil {
		t.Fatal(err)
	}
	if ctx.c.Org != nil || ctx.c.PlatformURL != "https://platform.rmia.io" || ctx.c.ClientID != "402182236742353178" {
		t.Fatalf("context = %+v", ctx.c)
	}
	if _, err := runWith(t, Deps{Context: ctx}, "config", "init", "--region", "us"); err == nil || !strings.Contains(err.Error(), "--client-id") {
		t.Fatalf("err = %v", err)
	}
}
