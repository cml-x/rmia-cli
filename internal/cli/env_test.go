package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/platform"
)

type apiCall struct {
	method, path, businessUnit string
	body                       map[string]any
}

// fakeAPI answers each "METHOD path" with the JSON given, and records the calls.
type fakeAPI struct {
	answers map[string]string
	calls   []apiCall
	archive []byte
}

func (f *fakeAPI) Call(_ context.Context, method, path, businessUnit string, in, out any) error {
	call := apiCall{method: method, path: path, businessUnit: businessUnit}
	if in != nil {
		data, _ := json.Marshal(in)
		_ = json.Unmarshal(data, &call.body)
	}
	f.calls = append(f.calls, call)
	answer, ok := f.answers[method+" "+path]
	if !ok {
		answer = "{}"
	}
	var status int
	if n, _ := fmt.Sscanf(answer, "!%d", &status); n == 1 {
		return &platform.APIError{Status: status, Message: strings.TrimSpace(answer[4:])}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(answer), out)
}

func (f *fakeAPI) Text(_ context.Context, path, businessUnit string) (string, string, error) {
	f.calls = append(f.calls, apiCall{method: "GET", path: path, businessUnit: businessUnit})
	if text, ok := f.answers["TEXT "+path]; ok {
		return text, "", nil
	}
	return "[Interface]\n", "prod-erp-wireguard.conf", nil
}

func (f *fakeAPI) Download(_ context.Context, path, businessUnit string) ([]byte, string, error) {
	f.calls = append(f.calls, apiCall{method: "GET", path: path, businessUnit: businessUnit})
	if f.archive == nil {
		return nil, "", &platform.APIError{Status: 409, Message: "empty"}
	}
	return f.archive, "orders-main.zip", nil
}

func (f *fakeAPI) last(method string) apiCall {
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].method == method {
			return f.calls[i]
		}
	}
	return apiCall{}
}

const envList = `{"envs":[
  {"name":"nabc","alias":"production","type":"production","targets":[{"name":"ntgt","alias":"paris-prod"}]},
  {"name":"ncloud","alias":"platform","type":"cloud"}
]}`

func inBusinessUnit(env *config.Named) *memContext {
	ctx := &memContext{}
	c, _ := ctx.Load()
	c.BusinessUnit = &config.Named{ID: "bu-1"}
	c.Environment = env
	ctx.c = c
	return ctx
}

func depsWith(ctx *memContext, api *fakeAPI) Deps {
	return Deps{Context: ctx, API: func() (PlatformAPI, error) { return api, nil }}
}

func TestSetEnvByAliasRecordsItsName(t *testing.T) {
	ctx := inBusinessUnit(nil)
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": envList}}
	if _, err := runWith(t, depsWith(ctx, api), "set-env", "Production"); err != nil {
		t.Fatal(err)
	}
	if ctx.c.Environment == nil || ctx.c.Environment.ID != "nabc" || api.calls[0].businessUnit != "bu-1" {
		t.Fatalf("environment = %+v, calls = %+v", ctx.c.Environment, api.calls)
	}
}

func TestEnvListLeavesOutWhatThePlatformMade(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": envList}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "env", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "production") || strings.Contains(out, "ncloud") || !strings.Contains(out, "*") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestEnvCreateSendsWhatTheConsoleSends(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/targets":       `{"targets":[{"name":"ntgt","alias":"paris-prod","cluster":{"clusterName":"paris-1"}}]}`,
		"POST /cloud/v1/environments": `{"name":"nnew","alias":"staging"}`,
	}}
	ctx := inBusinessUnit(nil)
	if _, err := runWith(t, depsWith(ctx, api), "env", "create", "--alias", " Staging ", "--target", "paris-prod", "--use"); err != nil {
		t.Fatal(err)
	}
	body := api.last("POST").body
	if body["alias"] != "staging" || body["type"] != "sandbox" || body["project"] != "bu-1" || body["allowTargetConflict"] != false {
		t.Fatalf("body = %+v", body)
	}
	if targets := body["targets"].([]any); len(targets) != 1 || targets[0] != "ntgt" {
		t.Fatalf("targets = %v", body["targets"])
	}
	if ctx.c.Environment.ID != "nnew" {
		t.Fatalf("--use did not record it: %+v", ctx.c.Environment)
	}
}

func TestEnvDeleteNamesWhatIsLeftAsTheConsoleDoes(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments":               envList,
		"GET /cloud/v1/environments/nabc/services": `{"services":[{"service":"integration-engine","name":"RMIA Integration Engine","configured":true},{"service":"logging","configured":false}]}`,
		"GET /cloud/v1/environments/nabc/links":    `{"links":[{"name":"erp"}]}`,
		"GET /cloud/v1/environments/nabc/policies": `{"policies":[]}`,
	}}
	_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "env", "delete", "production", "--yes")
	if err == nil || !strings.Contains(err.Error(), "delete first: Integration Engine, the link erp") {
		t.Fatalf("err = %v", err)
	}
	if api.last("DELETE").path != "" {
		t.Fatal("deleted anyway")
	}
}

func TestEnvDeleteOfAnEmptyEnvironmentForgetsItWhenChosen(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": envList}}
	ctx := inBusinessUnit(&config.Named{ID: "nabc"})
	if _, err := runWith(t, depsWith(ctx, api), "env", "delete", "nabc", "--yes"); err != nil {
		t.Fatal(err)
	}
	if api.last("DELETE").path != "/cloud/v1/environments/nabc" || ctx.c.Environment != nil {
		t.Fatalf("calls = %+v, environment = %+v", api.calls, ctx.c.Environment)
	}
}

func TestCommandsInAnEnvironmentNeedOne(t *testing.T) {
	_, err := runWith(t, depsWith(inBusinessUnit(nil), &fakeAPI{}), "service", "list")
	if err == nil || !strings.Contains(err.Error(), "rmia set-env") {
		t.Fatalf("err = %v", err)
	}
}

func TestTargetCreateRefusesAnUnhealthyCluster(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/clusters/paris-1": `{"name":"paris-1","status":"Disconnected"}`}}
	_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "target", "create", "--cluster", "paris-1", "--alias", "paris-dev")
	if err == nil || !strings.Contains(err.Error(), "unhealthy") {
		t.Fatalf("err = %v", err)
	}
}

func TestTargetCreateSendsWhatTheConsoleSends(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/clusters/paris-1": `{"name":"paris-1","status":"Healthy"}`,
		"POST /cloud/v1/targets":         `{"name":"nt1","cluster":{"clusterName":"paris-1","namespace":"nt1"}}`,
	}}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "target", "create", "--cluster", "paris-1", "--alias", " paris-dev "); err != nil {
		t.Fatal(err)
	}
	body := api.last("POST").body
	cluster := body["cluster"].(map[string]any)
	if body["alias"] != "paris-dev" || cluster["clusterName"] != "paris-1" || cluster["namespace"] != "" || body["type"] != nil {
		t.Fatalf("body = %+v", body)
	}
}

func TestServiceActivateThenApplyFollowsUntilSettled(t *testing.T) {
	pollInterval = 0
	api := &fakeAPI{answers: map[string]string{
		"POST /cloud/v1/environments/nabc/services/logging": `{"application":"nabc-logging","created":true}`,
		"GET /cloud/v1/environments/nabc/services/logging":  `{"service":"logging","name":"Log Exporter","configured":true,"state":"ready","label":"Ready","signal":"green"}`,
	}}
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api)
	if _, err := runWith(t, d, "service", "activate", "logging", "--set", "aggregator.replicas=2"); err != nil {
		t.Fatal(err)
	}
	props := api.last("POST").body["properties"].(map[string]any)
	if props["aggregator"].(map[string]any)["replicas"] != float64(2) {
		t.Fatalf("properties = %+v", props)
	}
	out, err := runWith(t, d, "service", "apply", "logging", "--wait", "1m")
	if err != nil {
		t.Fatal(err)
	}
	if api.last("POST").path != "/cloud/v1/environments/nabc/services/logging/apply" || !strings.Contains(out, "Ready (green)") {
		t.Fatalf("calls = %+v\n%s", api.calls, out)
	}
}

func TestServiceRefusesAnUnknownService(t *testing.T) {
	_, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), &fakeAPI{}), "service", "status", "camel")
	if err == nil || !strings.Contains(err.Error(), "integration-engine") {
		t.Fatalf("err = %v", err)
	}
}

func TestLinkCreateAndSetSendTheSettingsOfTheConsole(t *testing.T) {
	api := &fakeAPI{}
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api)
	if _, err := runWith(t, d, "link", "create", "erp", "--tunnel-address", "10.250.0.2", "--remote-network", "10.20.0.0/16"); err != nil {
		t.Fatal(err)
	}
	created := api.last("POST")
	settings := created.body["settings"].(map[string]any)
	if created.path != "/cloud/v1/environments/nabc/links" || created.body["name"] != "erp" || settings["engine"] != "wireguard" || settings["tunnelAddress"] != "10.250.0.2" {
		t.Fatalf("call = %+v", created)
	}
	if _, err := runWith(t, d, "link", "set", "erp", "--endpoint", "198.51.100.7:51820", "--peer-public-key", "k="); err != nil {
		t.Fatal(err)
	}
	changed := api.last("PATCH").body["settings"].(map[string]any)
	if changed["endpoint"] != "198.51.100.7:51820" || changed["wireguard"].(map[string]any)["peerPublicKey"] != "k=" {
		t.Fatalf("settings = %+v", changed)
	}
}

func TestLinkStatusShowsTheStateOfTheConsole(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments/nabc/links/erp/status": `{"name":"erp","application":"nabc-link-erp","engine":"wireguard","state":"waiting","label":"Waiting for the remote side","tone":"warning","awaitingFromRemote":["Remote entry point"],"fileAvailable":true}`,
	}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "link", "status", "erp")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Waiting for the remote side (orange)", "Remote entry point", "rmia link file erp"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestJSONOutputIsTheAnswerOfThePlatform(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments/nabc/policies/web/status": `{"name":"web","state":"ready","label":"Ready","signal":"green","rules":{"ingress":true}}`,
	}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "policy", "status", "web", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var read map[string]any
	if err := json.Unmarshal([]byte(out), &read); err != nil || read["label"] != "Ready" {
		t.Fatalf("out = %s, %v", out, err)
	}
}

func TestLogFlowNeedsADestination(t *testing.T) {
	_, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), &fakeAPI{}), "log", "flow", "create")
	if err == nil || !strings.Contains(err.Error(), "--destination") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnvFlagTakesAnAliasForOneCommand(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": envList}}
	if _, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nother"}), api), "policy", "list", "--env", "production"); err != nil {
		t.Fatal(err)
	}
	if api.last("GET").path != "/cloud/v1/environments/nabc/policies" {
		t.Fatalf("calls = %+v", api.calls)
	}
}

func TestCapacityListShowsWhatThePartOffers(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments/nabc/capacities/service/integration-engine": `{"application":"nabc-camel","capacities":[
		  {"capacity":"cis-registry","label":"Registry","enabled":true,"settings":{"server":"r.example.com"}},
		  {"capacity":"cis-maven","label":"Maven","enabled":false,"settings":{}}]}`,
	}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "capacity", "list", "service/integration-engine")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Enabled (green)", "Disabled (gray)", "r.example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestCapacityEnableAndDisableCallTheCapacityOfThePart(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"PUT /cloud/v1/environments/nabc/capacities/link/erp/pl-destinations":    `{"created":true}`,
		"DELETE /cloud/v1/environments/nabc/capacities/link/erp/pl-destinations": `{"removed":true}`,
	}}
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api)
	out, err := runWith(t, d, "capacity", "enable", "link/erp", "pl-destinations", "--set", "destinations=[]")
	if err != nil || !strings.Contains(out, "enabled") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, ok := api.last("PUT").body["properties"].(map[string]any)["destinations"]; !ok {
		t.Fatalf("body = %+v", api.last("PUT").body)
	}
	out, err = runWith(t, d, "capacity", "disable", "link/erp", "pl-destinations", "--yes")
	if err != nil || !strings.Contains(out, "disabled") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestCapacityNeedsAKindAndAName(t *testing.T) {
	_, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), &fakeAPI{}), "capacity", "list", "integration-engine")
	if err == nil || !strings.Contains(err.Error(), "<kind>/<name>") {
		t.Fatalf("err = %v", err)
	}
}
