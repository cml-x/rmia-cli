package cli

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

const deployedOrders = `{"applications":[
  {"name":"a1","alias":"orders","deployed":true,"components":[{"name":"orders","type":"integration"}]},
  {"name":"a2","alias":"billing","deployed":true,"components":[{"name":"billing","type":"integration"}]},
  {"name":"a3","alias":"draft","deployed":false,"components":[{"name":"draft","type":"integration"}]}]}`

func viewOf(query string) string {
	return "GET /platform/v1/query?velaql=" + url.QueryEscape(query+".status")
}

func podsOf(app string) string {
	return viewOf(`component-pod-view{appNs="nabc",appName=` + app + `}`)
}

func objectOf(kind, version, name string) string {
	return viewOf(`application-resource-detail-view{namespace="ntgt",cluster=paris,name=` + name + `,kind=` + kind + `,apiVersion=` + version + `}`)
}

func integrationAt(app, name string) string {
	return "GET /cloud/v1/environments/nabc/apps/app/" + app + "/resources/Integration/" + name
}

func running(t *testing.T) *observeAPI {
	api := observing(t)
	for key, answer := range map[string]string{
		"GET /platform/v1/integrations/envs/nabc/states": deployedOrders,
		"GET /cloud/v1/environments/nabc/services":       `{"services":[{"service":"logging","configured":true,"application":"nabc-logging"},{"service":"event-streams"}]}`,
		podsOf("a1"): `{"podList":[{"cluster":"paris","metadata":{"name":"orders-1","namespace":"ntgt"},"status":{"phase":"Running"}}]}`,
		podsOf("a2"): `{"podList":[{"cluster":"paris","metadata":{"name":"billing-1","namespace":"ntgt"},"status":{"phase":"Pending"}}]}`,
		viewOf(`pod-view{namespace="ntgt",name=orders-1,cluster=paris}`): `{"containers":[{"name":"integration",
			"resources":{"requests":{"cpu":"125m","memory":"256Mi"},"limits":{"cpu":"1","memory":"1Gi"},"usage":{"cpu":"5000000n","memory":"1024Ki"}},"status":{"restartCount":3}}],
			"events":[{"type":"Normal","reason":"Scheduled","message":"Successfully assigned ntgt/orders-1 to srv-secret","lastTimestamp":"2026-12-23T19:30:00Z"},
			{"type":"Normal","reason":"Old","message":"old","lastTimestamp":"2026-12-23T10:00:00Z"}]}`,
		viewOf(`pod-view{namespace="ntgt",name=billing-1,cluster=paris}`): `{"containers":[{"name":"integration","resources":{"requests":{"cpu":"0.5","memory":"512Mi"}}}],
			"events":[{"type":"Warning","reason":"FailedScheduling","message":"0/3 nodes are available: 3 Insufficient cpu.","eventTime":"2026-12-23T19:40:00.123456Z"}]}`,
		objectOf("Pod", "v1", "orders-1"): `{"resource":{"status":{"containerStatuses":[{"name":"integration","restartCount":3,
			"lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled","finishedAt":"2026-12-23T19:50:00Z"}}}]}}}`,
	} {
		api.answers[key] = answer
	}
	return api
}

func answerOf(t *testing.T, api *observeAPI, tool string, arguments map[string]any, into any) {
	t.Helper()
	text, failed := callText(t, agentOf(t, observedDeps(api)), tool, arguments)
	if failed {
		t.Fatal(text)
	}
	if err := json.Unmarshal([]byte(text), into); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
}

func TestEnvEventsTellTheProblemsFirstWithoutNamingTheServers(t *testing.T) {
	api := running(t)
	var answer struct{ Events []envEvent }
	answerOf(t, api, "env_events", nil, &answer)
	var reasons []string
	for _, e := range answer.Events {
		reasons = append(reasons, e.Reason)
		if strings.Contains(e.Message, "srv-secret") || strings.Contains(e.Message, "nodes") {
			t.Errorf("a server is described: %s", e.Message)
		}
	}
	if got := strings.Join(reasons, " "); got != "OOMKilled FailedScheduling Scheduled" {
		t.Fatalf("events = %s", got)
	}
	if e := answer.Events[0]; e.Count != 3 || e.Signal != "red" || !strings.Contains(e.Message, "more memory") {
		t.Errorf("%+v", e)
	}
	if e := answer.Events[1]; !strings.Contains(e.Message, "not enough CPU is free") {
		t.Errorf("%+v", e)
	}
	answerOf(t, api, "env_events", map[string]any{"warnings": true, "resource": "billing"}, &answer)
	if len(answer.Events) != 1 || answer.Events[0].Object != "integration/billing" {
		t.Errorf("%+v", answer.Events)
	}
	if text, failed := callText(t, agentOf(t, observedDeps(api)), "env_events", map[string]any{"resource": "draft"}); !failed {
		t.Error(text)
	}
}

func TestEnvUsageAddsUpTheInstances(t *testing.T) {
	var answer struct {
		Usage   sums
		Objects []objectUsage
	}
	answerOf(t, running(t), "env_usage", nil, &answer)
	if u := answer.Usage; u.Instances != 2 || u.Waiting != 1 || u.Reserved != (capacitySize{0.625, 768}) || u.Limit != (capacitySize{1, 1024}) || u.Used != (capacitySize{0.005, 1}) {
		t.Errorf("%+v", u)
	}
	if len(answer.Objects) != 2 || answer.Objects[0].Name != "orders" {
		t.Errorf("%+v", answer.Objects)
	}
}

func TestWhatCannotBeReadIsToldBesideTheRest(t *testing.T) {
	api := running(t)
	api.answers[podsOf("a2")] = "!500 view failed"
	var answer struct {
		Usage sums
		Notes []string
	}
	answerOf(t, api, "env_usage", nil, &answer)
	if answer.Usage.Instances != 1 || !strings.Contains(strings.Join(answer.Notes, "\n"), "integration billing could not be read") {
		t.Errorf("%+v", answer)
	}
}

func TestBuildQueueGivesThePositionAndTheReason(t *testing.T) {
	api := running(t)
	api.answers[integrationAt("a1", "orders")] = `{"present":true,"namespace":"ntgt","cluster":"paris","object":{"spec":{"git":{"url":"u"}},"status":{"phase":"Build Running"}}}`
	api.answers[integrationAt("a2", "billing")] = `{"present":true,"namespace":"ntgt","cluster":"paris","object":{"status":{"phase":"Building Kit","integrationKit":{"name":"kit-9"}}}}`
	api.answers[objectOf("Build", camelAPI, "orders")] = `{"resource":{"metadata":{"name":"orders","creationTimestamp":"2026-12-23T19:00:00Z"},"status":{"phase":"Running"}}}`
	api.answers[objectOf("Pod", "v1", "camel-k-orders-builder")] = `{"resource":{"status":{"initContainerStatuses":[{"name":"builder","state":{"terminated":{}}},{"name":"package","state":{"running":{}}}]}}}`
	api.answers[objectOf("Build", camelAPI, "kit-9")] = `{"resource":{"metadata":{"name":"kit-9","creationTimestamp":"2026-12-23T19:01:00Z"},"status":{"phase":"Scheduling","conditions":[
		{"type":"Scheduled","status":"False","message":"Maximum number of running builds (1) exceeded - the build (kit-9) gets enqueued"}]}}}`
	var answer struct {
		Running, Waiting int
		Builds           []queuedBuild
	}
	answerOf(t, api, "build_queue", nil, &answer)
	if answer.Running != 1 || answer.Waiting != 1 || len(answer.Builds) != 2 {
		t.Fatalf("%+v", answer)
	}
	if b := answer.Builds[0]; b.Integration != "orders" || b.Step != "package" || b.Position != 0 {
		t.Errorf("%+v", b)
	}
	if b := answer.Builds[1]; b.Integration != "billing" || b.Position != 1 || b.Reason != "Maximum number of running builds (1) exceeded" {
		t.Errorf("%+v", b)
	}
}

func built(t *testing.T) *observeAPI {
	api := running(t)
	api.answers[integrationAt("a1", "orders")] = `{"present":true,"namespace":"ntgt","cluster":"paris","object":{"spec":{"git":{"url":"https://bob:hunter2@vcs/unit/orders.git","tag":"1.0.0"}},"status":{"phase":"Error","image":"img"}}}`
	api.answers[objectOf("Build", camelAPI, "orders")] = `{"resource":{"metadata":{"name":"orders"},"spec":{"tasks":[{"builder":{"name":"builder"}},{"jib":{"name":"jib"}}]},
		"status":{"phase":"Failed","error":"compilation failure","startedAt":"2026-12-23T19:00:00Z","conditions":[
		{"type":"ContainerbuilderSucceeded","message":"{\"level\":\"info\",\"msg\":\"compiling\"}\nBUILD FAILURE"}]}}}`
	return api
}

func TestBuildLogsReadTheLinesOfTheBuild(t *testing.T) {
	api := built(t)
	at := time.Date(2026, 12, 23, 19, 1, 0, 0, time.UTC)
	api.logs = []map[string]any{
		{"_timestamp": at.Add(time.Second).UnixMicro(), "step": "builder", "message": "BUILD FAILURE password=hunter2"},
		{"_timestamp": at.UnixMicro(), "step": "builder", "message": `{"level":"info","msg":"compiling"}`},
	}
	var answer buildLogs
	answerOf(t, api, "build_logs", map[string]any{"integration": "orders", "step": "builder", "contains": "it's"}, &answer)
	if answer.Phase != "Failed" || answer.Error != "compilation failure" || len(answer.Lines) != 2 {
		t.Fatalf("%+v", answer)
	}
	if first := answer.Lines[0]; first.Message != "compiling" || first.Level != "INFO" {
		t.Errorf("%+v", first)
	}
	if strings.Contains(answer.Lines[1].Message, "hunter2") {
		t.Errorf("a password is shown: %s", answer.Lines[1].Message)
	}
	if sql := api.sql(); !strings.Contains(sql, "build = 'orders' AND step = 'builder'") || !strings.Contains(sql, "'it''s'") {
		t.Error(sql)
	}
	if text, failed := callText(t, agentOf(t, observedDeps(api)), "build_logs", map[string]any{"integration": "orders", "step": "x' OR '1'='1"}); !failed || !strings.Contains(text, "builder, jib") {
		t.Error(text)
	}
}

func TestBuildLogsFallBackOnWhatTheEngineKept(t *testing.T) {
	var answer buildLogs
	answerOf(t, built(t), "build_logs", map[string]any{"integration": "orders"}, &answer)
	if len(answer.Lines) != 2 || answer.Lines[1].Message != "BUILD FAILURE" || answer.Note == "" {
		t.Errorf("%+v", answer)
	}
}

func TestSourceGivesWhatIsDeployedOrWhatIsWritten(t *testing.T) {
	api := built(t)
	var answer sourceAnswer
	answerOf(t, api, "resource_source", map[string]any{"kind": "integration", "name": "orders"}, &answer)
	if !answer.Deployed || answer.Project != "orders" || answer.Tag != "1.0.0" || strings.Contains(answer.URL, "hunter2") {
		t.Errorf("%+v", answer)
	}
	api.answers[integrationAt("a2", "billing")] = "!404 none"
	api.answers["GET /platform/v1/integrations/a2/components/billing"] = `{"properties":"{\"sources\":[{\"name\":\"billing.yaml\",\"content\":\"- from: {}\"}]}"}`
	answer = sourceAnswer{}
	answerOf(t, api, "resource_source", map[string]any{"kind": "integration", "name": "billing"}, &answer)
	if answer.Deployed || answer.Mode != "inline" || len(answer.Routes) != 1 || answer.Routes[0].Content != "- from: {}" {
		t.Errorf("%+v", answer)
	}
}

const ordersCapacities = "/platform/v1/integrations/a1/envs/nabc/components/orders/capacities"

func TestScaleKeepsTheSettingsItIsNotGiven(t *testing.T) {
	api := running(t)
	api.answers["GET "+ordersCapacities] = `{"capacities":[{"capacity":"c-compute-resource","enabled":true,"settings":{"limitMemory":"2Gi","replicas":1}},{"capacity":"c-scale","enabled":true,"settings":{"minAvailable":"50%"}}]}`
	out, err := runWith(t, observedDeps(api), "integration", "scale", "orders", "--instances", "3", "--memory", "1Gi")
	if err != nil {
		t.Fatal(out, err)
	}
	want := map[string]string{
		"c-compute-resource": `{"limitMemory":"2Gi","requestMemory":"1Gi"}`,
		"c-scale":            `{"minAvailable":"50%","replicas":3}`,
	}
	for _, call := range api.calls {
		if call.method != "PUT" {
			continue
		}
		capacity := strings.TrimPrefix(call.path, ordersCapacities+"/")
		if sent, _ := json.Marshal(call.body["properties"]); string(sent) != want[capacity] {
			t.Errorf("%s %s", capacity, sent)
		}
		delete(want, capacity)
	}
	if len(want) != 0 {
		t.Errorf("not written: %v", want)
	}
}

func TestScaleRefusesWhatCouldNotRun(t *testing.T) {
	for _, args := range [][]string{
		{}, {"--instances", "0"}, {"--cpu", "50m"}, {"--memory", "64Mi"}, {"--memory", "1GB"}, {"--memory", "1Gi"}, {"--cpu", "2"},
	} {
		api := running(t)
		out, err := runWith(t, observedDeps(api), append([]string{"integration", "scale", "orders"}, args...)...)
		if err == nil || api.last("PUT").path != "" {
			t.Errorf("%v: %s", args, out)
		}
	}
}

func TestScaleLeavesTheInstancesToTheAutoscaling(t *testing.T) {
	const base = "/platform/v1/cms-clusters/c1/envs/nabc/components/events/capacities"
	for _, on := range []string{"true", "false"} {
		api := running(t)
		api.answers["GET /platform/v1/cms-clusters/envs/nabc/states"] = `{"applications":[{"name":"c1","alias":"events","components":[{"name":"events","type":"` + streamKinds[0].componentType + `"}]}]}`
		api.answers["GET "+base] = `{"capacities":[{"capacity":"cms-autoscaling","enabled":true,"settings":{"autoscaling":` + on + `,"replicas":2}}]}`
		out, err := runWith(t, observedDeps(api), "stream", "cluster", "scale", "events", "--instances", "3")
		if on == "true" && (err == nil || !strings.Contains(err.Error(), "autoscaling")) {
			t.Errorf("%s %v", out, err)
		}
		if on == "false" && (err != nil || api.last("PUT").path != base+"/cms-autoscaling") {
			t.Errorf("%s %v %+v", out, err, api.last("PUT"))
		}
	}
}

func TestAmountsOfTheCluster(t *testing.T) {
	for text, want := range map[string]float64{"125m": 0.125, "2": 2, "1500000n": 0.0015, "1Ki": 1024, "1Gi": 1 << 30, "1M": 1e6, "": 0} {
		if got := amountOf(text); got != want {
			t.Errorf("%q = %v", text, got)
		}
	}
}
