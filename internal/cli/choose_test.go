package cli

import (
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
)

// fakePrompt answers the questions as a person would: the choices and the lines, in order.
type fakePrompt struct {
	choices []int
	lines   []string
	asked   []string
}

func (f *fakePrompt) Choose(title string, items []string, _ int) (int, error) {
	f.asked = append(f.asked, title+": "+strings.Join(items, " | "))
	i := f.choices[0]
	f.choices = f.choices[1:]
	return i, nil
}

func (f *fakePrompt) Ask(question string) (string, error) {
	f.asked = append(f.asked, question)
	line := f.lines[0]
	f.lines = f.lines[1:]
	return line, nil
}

const twoEnvs = `{"envs":[{"name":"nabc","alias":"production","type":"production","targets":[]},{"name":"ndef","alias":"sandbox","targets":[]}]}`

func inOrganization() *memContext {
	ctx := &memContext{}
	c, _ := ctx.Load()
	c.Org = &config.Named{ID: "org-1"}
	ctx.c = c
	return ctx
}

func loginDeps(ctx *memContext, units fakeUnits, api *fakeAPI, ask Prompter) Deps {
	login := &fakeLogin{claims: map[string]any{
		"email": "ops@example.com", "urn:zitadel:iam:user:resourceowner:id": "org-1", "urn:zitadel:iam:user:resourceowner:name": "Acme",
	}}
	return Deps{
		Context: ctx, Credentials: &memCreds{}, Settings: settingsOf, Prompt: ask,
		BrowserAuth:   func(int) Authenticator { return login },
		BusinessUnits: func() (BusinessUnitLister, error) { return units, nil },
		API:           func() (PlatformAPI, error) { return api, nil },
	}
}

func TestLoginTakesTheOnlyBusinessUnitAndEnvironment(t *testing.T) {
	ctx := &memContext{}
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": `{"envs":[{"name":"nabc","alias":"production"}]}`}}
	out, err := runWith(t, loginDeps(ctx, fakeUnits{{ID: "111", Name: "PAYMENTS"}}, api, nil), "login")
	if err != nil {
		t.Fatal(err)
	}
	if ctx.c.BusinessUnit == nil || ctx.c.BusinessUnit.ID != "111" || len(ctx.c.BusinessUnits) != 1 {
		t.Fatalf("context = %+v", ctx.c)
	}
	if ctx.c.Environment == nil || ctx.c.Environment.ID != "nabc" {
		t.Fatalf("environment = %+v", ctx.c.Environment)
	}
	// The platform prepares the business unit and the user in it, as when the console chooses it.
	if call := api.last("POST"); call.path != "/core/setup/users/self/ensure?check=vsc,velaux" || call.businessUnit != "111" {
		t.Fatalf("calls = %+v", api.calls)
	}
	if !strings.Contains(out, "PAYMENTS (111)") || !strings.Contains(out, "production (nabc)") {
		t.Fatalf("output = %s", out)
	}
}

func TestLoginLetsThePersonChooseAmongSeveral(t *testing.T) {
	ctx := &memContext{}
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": twoEnvs}}
	ask := &fakePrompt{choices: []int{1, 1}}
	units := fakeUnits{{ID: "111", Name: "PAYMENTS"}, {ID: "222", Name: "LOGISTICS"}}
	if _, err := runWith(t, loginDeps(ctx, units, api, ask), "login"); err != nil {
		t.Fatal(err)
	}
	if ctx.c.BusinessUnit.ID != "222" || ctx.c.Environment.ID != "ndef" {
		t.Fatalf("context = %+v", ctx.c)
	}
	if len(ask.asked) != 2 || !strings.Contains(ask.asked[0], "LOGISTICS  222") {
		t.Fatalf("asked = %q", ask.asked)
	}
}

func TestLoginWithoutTerminalSaysWhatToRun(t *testing.T) {
	ctx := &memContext{}
	units := fakeUnits{{ID: "111", Name: "PAYMENTS"}, {ID: "222", Name: "LOGISTICS"}}
	out, err := runWith(t, loginDeps(ctx, units, &fakeAPI{}, nil), "login")
	if err != nil {
		t.Fatal(err)
	}
	if ctx.c.BusinessUnit != nil || len(ctx.c.BusinessUnits) != 2 {
		t.Fatalf("context = %+v", ctx.c)
	}
	if !strings.Contains(out, "rmia set-bu <name or id>") || !strings.Contains(out, "LOGISTICS  222") {
		t.Fatalf("output = %s", out)
	}
}

func TestLoginCreatesTheFirstBusinessUnitInCapitals(t *testing.T) {
	ctx := &memContext{}
	api := &fakeAPI{answers: map[string]string{
		"POST https://platform.rmia.io/api/auth-server/business-units": `{"success":true,"data":{"id":"333","name":"TEAM-A"}}`,
		"GET /cloud/v1/environments":                                   `{"envs":[]}`,
	}}
	ask := &fakePrompt{lines: []string{"team-a", ""}}
	out, err := runWith(t, loginDeps(ctx, fakeUnits{}, api, ask), "login")
	if err != nil {
		t.Fatal(err)
	}
	created := api.calls[0]
	if created.path != "https://platform.rmia.io/api/auth-server/business-units" || created.body["name"] != "TEAM-A" {
		t.Fatalf("calls = %+v", api.calls)
	}
	if ctx.c.BusinessUnit == nil || ctx.c.BusinessUnit.ID != "333" || ctx.c.Environment != nil {
		t.Fatalf("context = %+v", ctx.c)
	}
	if !strings.Contains(out, "rmia env create") {
		t.Fatalf("output = %s", out)
	}
}

func TestBUCreateRefusesALongName(t *testing.T) {
	ctx := inOrganization()
	api := &fakeAPI{}
	if _, err := runWith(t, depsWith(ctx, api), "bu", "create", "a-name-too-long"); err == nil || len(api.calls) != 0 {
		t.Fatalf("err = %v, calls = %+v", err, api.calls)
	}
}

func TestSwitchBUWithoutTerminalListsThem(t *testing.T) {
	ctx := inOrganization()
	units := fakeUnits{{ID: "111", Name: "PAYMENTS"}, {ID: "222", Name: "LOGISTICS"}}
	d := Deps{Context: ctx, BusinessUnits: func() (BusinessUnitLister, error) { return units, nil }}
	if _, err := runWith(t, d, "switch-bu"); err == nil || !strings.Contains(err.Error(), "LOGISTICS  222") {
		t.Fatalf("err = %v", err)
	}
	d.Prompt = &fakePrompt{choices: []int{0}}
	if _, err := runWith(t, d, "switch-bu"); err != nil || ctx.c.BusinessUnit.ID != "111" {
		t.Fatalf("err = %v, context = %+v", err, ctx.c)
	}
}

func TestACommandWithoutEnvironmentAsksForIt(t *testing.T) {
	ctx := inBusinessUnit(nil)
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": twoEnvs}}
	d := depsWith(ctx, api)
	d.Prompt = &fakePrompt{choices: []int{0}}
	if _, err := runWith(t, d, "service", "list"); err != nil {
		t.Fatal(err)
	}
	if ctx.c.Environment == nil || ctx.c.Environment.ID != "nabc" {
		t.Fatalf("environment = %+v", ctx.c.Environment)
	}
}

func TestMCPKeepsBUCreateOnTheMachine(t *testing.T) {
	for _, tool := range hostedTools() {
		if tool.Command == "bu create" {
			t.Fatal("bu create is served by the hosted server")
		}
	}
}
