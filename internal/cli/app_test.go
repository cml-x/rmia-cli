package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
)

const appBase = "GET /cloud/v1/environments/nabc/apps/service/integration-engine"

func TestAppShowSaysWhereTheApplicationStands(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{appBase: `{
	  "kind":"service","name":"integration-engine","environment":"nabc","application":"nabc-camel","component":"nabc-camel-integration-service",
	  "state":"retrying","label":"Retrying after an error","signal":"orange","detail":"A step failed. The platform is trying it again.",
	  "phase":"runningWorkflow","problems":[{"source":"step","title":"Step \"deploy\" failed","message":"image not found"}],
	  "revision":{"name":"nabc-camel-v3","version":3},"counts":{"components":1,"resources":4},"environments":["nabc"]}`}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "app", "show", "service/integration-engine")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Application nabc-camel, component nabc-camel-integration-service", "Retrying after an error (orange)", "image not found", "1 components, 4 resources", "nabc-camel-v3 (version 3)"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestAppJSONIsTheAnswerOfThePlatform(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{appBase + "/instances": `{"application":"nabc-camel","instances":[{"name":"op-1","label":"Running","signal":"green","extra":"kept"}]}`}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "app", "instances", "service/integration-engine", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var read struct {
		Instances []map[string]any `json:"instances"`
	}
	if err := json.Unmarshal([]byte(out), &read); err != nil || read.Instances[0]["extra"] != "kept" {
		t.Fatalf("out = %s, %v", out, err)
	}
}

func TestAppInstanceShowsContainersAndEvents(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{appBase + "/instances/op-1": `{"application":"nabc-camel",
	  "instance":{"name":"op-1","label":"Running","signal":"green"},
	  "containers":[{"name":"operator","label":"Waiting: CrashLoopBackOff","signal":"red","restarts":4}],
	  "events":[{"type":"Warning","signal":"red","reason":"BackOff","message":"Back-off restarting"}]}`}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "app", "instance", "service/integration-engine", "op-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Waiting: CrashLoopBackOff (red)", "BackOff", "Back-off restarting"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestAppPagesTheRevisions(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{appBase + "/revisions?page=2&pageSize=5": `{"total":7,"revisions":[{"version":"v2","label":"complete","signal":"green"}]}`}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "app", "revisions", "service/integration-engine", "--page", "2", "--page-size", "5")
	if err != nil || !strings.Contains(out, "7 revisions in all") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestAppReadsAnApplicationOfTheEnvironmentByItsName(t *testing.T) {
	api := &fakeAPI{}
	if _, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "app", "resources", "app/nabc-network"); err != nil {
		t.Fatal(err)
	}
	if api.last("GET").path != "/cloud/v1/environments/nabc/apps/app/nabc-network/resources" {
		t.Fatalf("calls = %+v", api.calls)
	}
}

func TestAppReadsAnObjectByTheNameOfItsKind(t *testing.T) {
	const integrations, groups = "GET /platform/v1/integrations/envs/nabc/states", "GET /platform/v1/capsules/envs/nabc/states"
	for part, c := range map[string]struct{ application, refused string }{
		"integration/orders":   {"a1", ""},
		"integration/a1":       {"a1", ""},
		"integration/billing":  {"g1", ""},
		"integration-group/g1": {"g1", ""},
		"integration/nope":     {"", `no integration "nope"`},
		"integrations/orders":  {"", "the kinds being service"},
	} {
		t.Run(part, func(t *testing.T) {
			api := &fakeAPI{answers: map[string]string{
				integrations: `{"applications":[{"name":"a1","components":[{"name":"orders","type":"integration"}]}]}`,
				groups:       `{"applications":[{"name":"g1","components":[{"name":"billing","type":"integration"}]}]}`,
			}}
			_, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "app", "revisions", part)
			if c.refused != "" {
				if err == nil || !strings.Contains(err.Error(), c.refused) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil || !strings.HasPrefix(api.last("GET").path, "/cloud/v1/environments/nabc/apps/app/"+c.application+"/revisions") {
				t.Fatalf("%v, calls = %+v", err, api.calls)
			}
		})
	}
}

func TestTheKindsOfThePartsAreThoseOfTheMCPTools(t *testing.T) {
	kinds := objectKinds()
	for _, m := range mcpKinds {
		if _, ok := kinds[m.Value]; !ok {
			t.Errorf("rmia app does not read %s", m.Value)
		}
	}
}

func TestServiceRecycleNeedsAConfirmation(t *testing.T) {
	api := &fakeAPI{}
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api)
	if _, err := runWith(t, d, "service", "recycle", "logging"); err == nil || !strings.Contains(err.Error(), "Confirm with --yes") || api.last("POST").path != "" {
		t.Fatalf("%v, calls = %+v", err, api.calls)
	}
	if _, err := runWith(t, d, "service", "recycle", "logging", "--yes"); err != nil || api.last("POST").path != "/cloud/v1/environments/nabc/services/logging/recycle" {
		t.Fatalf("%v, calls = %+v", err, api.calls)
	}
}
