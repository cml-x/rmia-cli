package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
)

func inProd() *memContext {
	ctx := inBusinessUnit(&config.Named{ID: "nabc", Name: "production"})
	ctx.c.PlatformURL = "https://eu.platform.rmia.io"
	return ctx
}

const integrationStates = `{"environment":"nabc","total":2,"applications":[
  {"name":"a1","alias":"orders","label":"Running","signal":"green","components":[{"name":"orders","type":"integration"}]},
  {"name":"a2","alias":"billing","label":"Deployment failed","signal":"red","components":[{"name":"billing","type":"integration"}]}
]}`

func TestIntegrationCreateSendsTheRoutesInlineThenApplies(t *testing.T) {
	dir := t.TempDir()
	routes := filepath.Join(dir, "orders.yaml")
	if err := os.WriteFile(routes, []byte("- from:\n    uri: timer:tick\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments":                        envList,
		"POST /platform/v1/integrations/create":             `{"environment":"nabc","application":"a9","component":"orders"}`,
		"POST /platform/v1/integrations/a9/envs/nabc/apply": `{"workflow":"workflow-nabc"}`,
	}}
	out, err := runWith(t, depsWith(inProd(), api), "integration", "create", "orders", "--routes", routes, "--apply")
	if err != nil {
		t.Fatal(err)
	}
	create := api.last("POST")
	for _, call := range api.calls {
		if call.path == "/platform/v1/integrations/create" {
			create = call
		}
	}
	properties := create.body["properties"].(map[string]any)
	sources := properties["sources"].([]any)
	source := sources[0].(map[string]any)
	if properties["mode"] != "inline" || source["name"] != "orders.yaml" || source["language"] != "yaml" || !strings.Contains(source["content"].(string), "timer:tick") {
		t.Fatalf("properties = %+v", properties)
	}
	if create.body["envName"] != "nabc" || create.body["envAlias"] != "production" || create.body["name"] != "orders" {
		t.Fatalf("body = %+v", create.body)
	}
	if !strings.Contains(out, "Applying a9 in nabc with workflow-nabc") {
		t.Fatalf("out = %q", out)
	}
}

func TestIntegrationCreateFromAProjectAtATag(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments":                        envList,
		"GET /assets/v1/repositories/bu-1/billing":          `{"data":{"name":"billing","clone_url":"https://git.example/bu-1/billing.git","default_branch":"main","owner":{"login":"bu-1"}}}`,
		"GET /assets/v1/bu-1/repositories/billing/releases": `{"data":[{"tag_name":"v1.2.0"}]}`,
	}}
	if _, err := runWith(t, depsWith(inProd(), api), "integration", "create", "billing", "--project", "billing", "--ref", "v1.2.0"); err != nil {
		t.Fatal(err)
	}
	properties := api.last("POST").body["properties"].(map[string]any)
	git := properties["git"].(map[string]any)
	if properties["mode"] != "project" || git["tag"] != "v1.2.0" || git["url"] != "https://git.example/bu-1/billing.git" || git["branch"] != nil {
		t.Fatalf("properties = %+v", properties)
	}
}

func TestIntegrationCreateRefusesBothSources(t *testing.T) {
	_, err := runWith(t, depsWith(inProd(), &fakeAPI{}), "integration", "create", "x", "--routes", "a.yaml", "--project", "p")
	if err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("err = %v", err)
	}
}

func TestIntegrationApplyFindsItByItsAlias(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /platform/v1/integrations/envs/nabc/states":    integrationStates,
		"POST /platform/v1/integrations/a2/envs/nabc/apply": `{"workflow":"workflow-nabc-billing"}`,
	}}
	if _, err := runWith(t, depsWith(inProd(), api), "integration", "apply", "billing", "--workflow", "component"); err != nil {
		t.Fatal(err)
	}
	apply := api.last("POST")
	if apply.path != "/platform/v1/integrations/a2/envs/nabc/apply" || apply.body["workflow"] != "component" || apply.body["force"] != false {
		t.Fatalf("apply = %+v", apply)
	}
}

func TestIntegrationUnknownNameSaysHowToList(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /platform/v1/integrations/envs/nabc/states": integrationStates}}
	_, err := runWith(t, depsWith(inProd(), api), "integration", "recycle", "nope")
	if err == nil || !strings.Contains(err.Error(), "rmia integration list") {
		t.Fatalf("err = %v", err)
	}
}

func TestIntegrationDeleteGoesThroughTheGuardedRoute(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /platform/v1/integrations/envs/nabc/states": integrationStates,
		"POST /platform/v1/integrations/a1/remove":       "!409 a1 is deployed in nabc. Recycle it from all environments first",
	}}
	_, err := runWith(t, depsWith(inProd(), api), "integration", "delete", "orders", "--yes")
	if err == nil || !strings.Contains(err.Error(), "Recycle it from all environments first") {
		t.Fatalf("err = %v", err)
	}
}

func TestIntegrationStatusReadsTheViewOfTheConsole(t *testing.T) {
	view := `{"kind":"integration","name":"orders","alias":"Orders","environment":"nabc","application":"a1","component":"orders",
	  "state":{"label":"Running","signal":"green","detail":"Everything is deployed and ready."},"problems":[],
	  "components":[{"name":"orders","type":"integration","label":"Healthy","signal":"green","capacities":["c-jvm"]}],
	  "instances":[{"name":"orders-7d9","label":"Running","signal":"green","ready":"1/1","restarts":0,"node":"n1"}],
	  "details":{"phase":"Running","runtime":"quarkus@3.8.1"},"page":"/runtime/integrations/a1/orders/overview?env=nabc"}`
	api := &fakeAPI{answers: map[string]string{
		"GET https://eu.platform.rmia.io/runtime/api/view?kind=integration&name=orders&env=nabc": view,
	}}
	out, err := runWith(t, depsWith(inProd(), api), "integration", "status", "orders")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Running (green)", "runtime", "quarkus@3.8.1", "orders-7d9", "https://eu.platform.rmia.io/runtime/integrations/a1/orders/overview?env=nabc"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
}

func TestStreamCreateNeedsEventStreams(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments/nabc/services/event-streams": `{"service":"event-streams","configured":false,"state":"none"}`,
	}}
	_, err := runWith(t, depsWith(inProd(), api), "stream", "cluster", "create", "bus")
	if err == nil || !strings.Contains(err.Error(), "Event Streams is not active in nabc") {
		t.Fatalf("err = %v", err)
	}
}

func TestStreamTopicListKeepsThoseOfACluster(t *testing.T) {
	api := &fakeAPI{}
	if _, err := runWith(t, depsWith(inProd(), api), "stream", "topic", "list", "--cluster", "bus"); err != nil {
		t.Fatal(err)
	}
	if got := api.calls[0].path; got != "/platform/v1/cms-topics/envs/nabc/states?labels=cms.camelx.io%2Fcluster%3Dbus" {
		t.Fatalf("path = %s", got)
	}
}

func TestStreamTopicListReadsTheProblemsAsThePlatformGivesThem(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /platform/v1/cms-topics/envs/nabc/states": `{"applications":[{"name":"t1","alias":"orders","label":"Failed","signal":"red",
	  "problems":[{"source":"step","title":"Step \"deploy\" failed","message":"topic refused"}],"components":[]}]}`}}
	out, err := runWith(t, depsWith(inProd(), api), "stream", "topic", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "orders") {
		t.Fatalf("output = %s", out)
	}
}

func TestCapacitySetGoesToTheComponentInTheEnvironment(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /platform/v1/api-gateways/envs/nabc/states":   `{"applications":[{"name":"g1","alias":"edge","components":[]}]}`,
		"GET /platform/v1/api-gateways/g1/envs/nabc/state": `{"components":[{"name":"edge-security-policy","type":"security-policy"},{"name":"edge","type":"gateway"}]}`,
	}}
	if _, err := runWith(t, depsWith(inProd(), api), "api", "gateway", "capacity", "set", "edge", "proxy-resources", "--set", "cpu=500m"); err != nil {
		t.Fatal(err)
	}
	set := api.last("PUT")
	if set.path != "/platform/v1/api-gateways/g1/envs/nabc/components/edge/capacities/proxy-resources" || set.body["properties"].(map[string]any)["cpu"] != "500m" {
		t.Fatalf("set = %+v", set)
	}
}

func TestSecretDistributeNamesItAfterTheEnvironment(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments":               envList,
		"GET /secret/v1/project/configs/orders-db": `{"name":"orders-db","namespace":"bu-ns","template":{"name":"postgres-credentials"}}`,
		"GET /cloud/v1/targets":                    `{"targets":[{"name":"ntgt","cluster":{"clusterName":"paris","namespace":"prod-ns"}},{"name":"other","cluster":{"clusterName":"x","namespace":"y"}}]}`,
		"POST /secret/v1/project/distributions":    `{"distributions":["d0123"]}`,
	}}
	if _, err := runWith(t, depsWith(inProd(), api), "secret", "distribute", "orders-db"); err != nil {
		t.Fatal(err)
	}
	post := api.last("POST")
	targets := post.body["targets"].([]any)
	if post.body["name"] != "nabc" || len(targets) != 1 || targets[0].(map[string]any)["clusterName"] != "paris" {
		t.Fatalf("post = %+v", post)
	}
}

func TestSecretCreateTakesNoValueFromTheCommandLine(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /secret/v1/config_templates/postgres-credentials": `{"name":"postgres-credentials","namespace":"vela-system","sensitive":true}`,
	}}
	_, err := runWith(t, depsWith(inProd(), api), "secret", "create", "postgres-credentials", "orders-db")
	if err == nil || !strings.Contains(err.Error(), "--file or --stdin") {
		t.Fatalf("err = %v", err)
	}
}

const groupStates = `{"applications":[{"name":"g1","alias":"finance","components":[
  {"name":"invoices","alias":"Invoices","type":"integration","label":"Healthy","signal":"green"},
  {"name":"data","type":"pvc"}
]}]}`

func TestIntegrationListShowsThoseOfTheGroups(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /platform/v1/integrations/envs/nabc/states": integrationStates,
		"GET /platform/v1/capsules/envs/nabc/states":     groupStates,
	}}
	out, err := runWith(t, depsWith(inProd(), api), "integration", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "g1/invoices") || strings.Contains(out, "g1/data") || !strings.Contains(out, "a2") {
		t.Fatalf("out = %q", out)
	}
}

func TestAnIntegrationOfAGroupIsAppliedThroughTheGroup(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /platform/v1/capsules/envs/nabc/states":    groupStates,
		"POST /platform/v1/capsules/g1/envs/nabc/apply": `{"workflow":"workflow-nabc-invoices"}`,
	}}
	out, err := runWith(t, depsWith(inProd(), api), "integration", "apply", "Invoices", "--workflow", "component")
	if err != nil {
		t.Fatal(err)
	}
	apply := api.last("POST")
	if apply.path != "/platform/v1/capsules/g1/envs/nabc/apply" || apply.body["component"] != "invoices" || !strings.Contains(out, "g1/invoices") {
		t.Fatalf("apply = %+v, out = %q", apply, out)
	}
}

func TestAnIntegrationOfAGroupIsRecycledWithItsGroup(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /platform/v1/capsules/envs/nabc/states": groupStates}}
	_, err := runWith(t, depsWith(inProd(), api), "integration", "recycle", "invoices")
	if err == nil || !strings.Contains(err.Error(), "rmia group recycle g1") {
		t.Fatalf("err = %v", err)
	}
}

func TestAnAPIInstanceIsCreatedInItsGroupThroughTheGroup(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments":             envList,
		"POST /platform/v1/gateways/shop/create": `{"application":"shop","component":"orders-api"}`,
	}}
	out, err := runWith(t, depsWith(inProd(), api), "api", "instance", "create", "orders-api", "--group", "shop")
	if err != nil {
		t.Fatal(err)
	}
	create := api.last("POST")
	if create.path != "/platform/v1/gateways/shop/create" || create.body["group"] != nil || !strings.Contains(out, "rmia api instance apply shop/orders-api") {
		t.Fatalf("create = %+v, out = %q", create, out)
	}
}

func TestATopicIsFoundByItsNameWithDotsOrDashes(t *testing.T) {
	const topic = `{"name":"t1","alias":"","label":"Running","signal":"green","components":[{"name":"orders-created","type":"cms-topic"}]}`
	for _, name := range []string{"orders.created", "orders-created"} {
		api := &fakeAPI{answers: map[string]string{
			"GET /platform/v1/cms-topics/envs/nabc/states":   `{"applications":[` + topic + `]}`,
			"GET /platform/v1/cms-topics/t1/envs/nabc/state": topic,
		}}
		if _, err := runWith(t, depsWith(inProd(), api), "stream", "topic", "apply", name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := api.last("POST").path; got != "/platform/v1/cms-topics/t1/envs/nabc/apply" {
			t.Fatalf("%s: path = %s", name, got)
		}
	}
}

func TestRecycleSaysWhatDependsOnItFirst(t *testing.T) {
	const (
		states     = "GET /platform/v1/integrations/envs/nabc/states"
		dependents = "GET /platform/v1/integrations/a1/envs/nabc/dependents"
		recycle    = "POST /platform/v1/integrations/a1/envs/nabc/recycle"
		one        = `{"total":1,"dependents":[{"name":"orders-x1","alias":"orders-api","type":"api-instance","application":"a9"}]}`
	)
	for name, c := range map[string]struct {
		answer  string
		args    []string
		refused string
	}{
		"something depends on it": {one, nil, "orders-api (api-instance)"},
		"confirmed":               {one, []string{"--yes"}, ""},
		"nothing depends on it":   {`{"total":0,"dependents":[]}`, nil, "Confirm with --yes"},
		"an older platform":       {"!404 Route not found", nil, "Confirm with --yes"},
		"it could not be read":    {"!503 the environment does not answer", nil, "--yes undeploys it without the check"},
	} {
		t.Run(name, func(t *testing.T) {
			api := &fakeAPI{answers: map[string]string{states: integrationStates, dependents: c.answer, recycle: `{}`}}
			_, err := runWith(t, depsWith(inProd(), api), append([]string{"integration", "recycle", "orders"}, c.args...)...)
			stopped := false
			for _, call := range api.calls {
				stopped = stopped || call.method == "POST"
			}
			if c.refused == "" {
				if err != nil || !stopped {
					t.Fatalf("err = %v, stopped = %v", err, stopped)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.refused) || stopped {
				t.Fatalf("err = %v, stopped = %v", err, stopped)
			}
		})
	}
}

const crashing = `{"kind":"integration","name":"orders","state":{"label":"Running","signal":"green","detail":"Everything is deployed and ready."},` +
	`"instances":[{"name":"orders-1","label":"Running","signal":"green"},{"name":"orders-2","label":"CrashLoopBackOff, restarted 5 times","signal":"red","restarts":5}],"page":"/runtime/orders"}`

const ordersView = "GET https://eu.platform.rmia.io/runtime/api/view?kind=integration&name=orders&env=nabc"

func TestStatusIsNotGreenWhileAnInstanceKeepsStopping(t *testing.T) {
	for name, c := range map[string]struct{ view, signal, label string }{
		"it keeps stopping":   {crashing, "red", "CrashLoopBackOff, restarted 5 times"},
		"it restarted lately": {strings.ReplaceAll(crashing, `"red"`, `"orange"`), "orange", "CrashLoopBackOff, restarted 5 times"},
		"it is well":          {strings.ReplaceAll(crashing, `"red"`, `"green"`), "green", "Running"},
		"it is deploying":     {strings.Replace(crashing, `"green"`, `"blue"`, 1), "blue", "Running"},
	} {
		t.Run(name, func(t *testing.T) {
			api := &fakeAPI{answers: map[string]string{ordersView: c.view}}
			text, err := runWith(t, depsWith(inProd(), api), "integration", "status", "orders", "-o", "json")
			var v view
			if err != nil || json.Unmarshal([]byte(text), &v) != nil {
				t.Fatalf("%v, %s", err, text)
			}
			if v.State.Signal != c.signal || v.State.Label != c.label || v.Page != "/runtime/orders" || len(v.Instances) != 2 {
				t.Fatalf("%s", text)
			}
		})
	}
}

func TestApplySaysThatTheInstanceKeepsStopping(t *testing.T) {
	pollInterval = 0
	for name, c := range map[string]struct {
		view, says string
		reads      int
	}{
		"it keeps stopping":           {crashing, "CrashLoopBackOff", 1},
		"it runs":                     {strings.ReplaceAll(crashing, `"red"`, `"green"`), "Running", 1 + steadyReads},
		"its instances are not known": {"!502 The platform could not be read", "Running", 1},
	} {
		t.Run(name, func(t *testing.T) {
			api := &fakeAPI{answers: map[string]string{
				"GET /platform/v1/integrations/envs/nabc/states":         integrationStates,
				"GET /platform/v1/integrations/a1/envs/nabc/state":       `{"name":"a1","label":"Running","signal":"green"}`,
				strings.Replace(ordersView, "name=orders", "name=a1", 1): c.view,
			}}
			text, err := runWith(t, depsWith(inProd(), api), "integration", "apply", "orders", "--wait", "1m")
			if err != nil || !strings.Contains(text, "a1   "+c.says) || strings.Contains(text, "integration status a1") != (c.says != "Running") {
				t.Fatalf("%v, %s", err, text)
			}
			reads := 0
			for _, call := range api.calls {
				if strings.Contains(call.path, "/api/view") {
					reads++
				}
			}
			if reads != c.reads {
				t.Fatalf("%d reads of the instances, want %d", reads, c.reads)
			}
		})
	}
}
