package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cml-x/rmia-cli/internal/platform"
)

// observeAPI is a platform with two business units, A and B, whose user belongs to A alone and
// sees one environment of it. Like the real one, it answers for the business unit of the call.
type observeAPI struct {
	fakeAPI
	mu   sync.Mutex
	logs []map[string]any
	// asked are the calls made to the monitoring app.
	asked []apiCall
	at    map[string]string
}

const (
	unitA = "bu-1"
	unitB = "bu-2"
)

func (f *observeAPI) Call(ctx context.Context, method, path, businessUnit string, in, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if businessUnit != unitA {
		return &platform.APIError{Status: 403, Message: "not a member"}
	}
	address, err := url.Parse(path)
	if err != nil {
		return err
	}
	if i := strings.Index(address.Path, observeBase); i >= 0 {
		data, _ := json.Marshal(in)
		call := apiCall{method: method, path: path, businessUnit: businessUnit}
		_ = json.Unmarshal(data, &call.body)
		f.asked = append(f.asked, call)
		short := address.Path[i+len(observeBase):]
		if strings.Contains(short, unitB) {
			return &platform.APIError{Status: 401}
		}
		if answer, ok := f.at[short]; ok {
			var status int
			if n, _ := fmt.Sscanf(answer, "!%d", &status); n == 1 {
				return &platform.APIError{Status: status}
			}
			return json.Unmarshal([]byte(answer), out)
		}
		if strings.HasPrefix(short, "/logs/") {
			data, _ := json.Marshal(map[string]any{"hits": f.logs})
			return json.Unmarshal(data, out)
		}
		return &platform.APIError{Status: 404}
	}
	return f.fakeAPI.Call(ctx, method, path, businessUnit, in, out)
}

func (f *observeAPI) sql() string {
	for i := len(f.asked) - 1; i >= 0; i-- {
		if query, ok := f.asked[i].body["query"].(map[string]any); ok {
			return query["sql"].(string)
		}
	}
	return ""
}

func observing(t *testing.T) *observeAPI {
	t.Helper()
	real := observeNow
	observeNow = func() time.Time { return time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { observeNow = real })
	return &observeAPI{at: map[string]string{}, fakeAPI: fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments":                     envList,
		"GET /platform/v1/integrations/envs/nabc/states": integrationStates,
		"GET /platform/v1/api-gateways/envs/nabc/states": `{"applications":[{"name":"g1","alias":"edge","components":[{"name":"edge","type":"gateway"}]}]}`,
	}}}
}

func observedDeps(api *observeAPI) Deps {
	return Deps{Context: inProd(), API: func() (PlatformAPI, error) { return api, nil }}
}

func logHit(at time.Time, level, message string) map[string]any {
	return map[string]any{
		"_timestamp": at.UnixMicro(), "level": level, "message": message, "logger": "create", "k8s_pod_name": "orders-7d-abcde",
		"service_name": "orders", "service_namespace": "production", "trace_id": strings.Repeat("a", 32),
	}
}

func TestTheStreamOfAnEnvironmentIsNamedAsTheStoreNamesIt(t *testing.T) {
	for environment, want := range map[string]string{
		"production": `"production"`, "Sandbox": `"sandbox"`, "E2E-vps": `"e2e_vps"`, "a - b": `"a_b"`,
		`dev" WHERE 1=1 --`: `"dev_where_1_1_"`,
	} {
		if got := streamOf(environment); got != want {
			t.Errorf("streamOf(%q) = %s, want %s", environment, got, want)
		}
	}
}

func TestLogsAreThoseOfTheObjectOldestFirst(t *testing.T) {
	api := observing(t)
	now := observeNow()
	api.logs = []map[string]any{logHit(now, "ERROR", "second"), logHit(now.Add(-time.Minute), "INFO", "first")}
	text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "integration", "name": "orders", "level": "warn", "contains": "Se"})
	if failed {
		t.Fatal(text)
	}
	var answer logsAnswer
	if err := json.Unmarshal([]byte(text), &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Lines) != 2 || answer.Lines[0].Message != "first" || answer.Lines[1].TraceID == "" || answer.NextCursor != "" {
		t.Fatalf("answer = %+v", answer)
	}
	for _, want := range []string{`FROM "production" WHERE service_name = 'orders'`, `upper(level) IN ('ERROR', 'FATAL', 'SEVERE', 'CRITICAL', 'WARN', 'WARNING')`, `strpos(lower(message), 'se') > 0`} {
		if !strings.Contains(api.sql(), want) {
			t.Errorf("no %s in %s", want, api.sql())
		}
	}
	query := api.asked[0].body["query"].(map[string]any)
	if query["size"] != float64(usualLines+1) || query["end_time"].(float64)-query["start_time"].(float64) != float64(defaultWindow.Microseconds()) {
		t.Errorf("query = %v", query)
	}
}

func TestLogsGoOnFromTheCursorWithoutLosingLinesOfTheSameTime(t *testing.T) {
	api := observing(t)
	at := observeNow().Add(-time.Hour)
	api.logs = []map[string]any{logHit(at, "INFO", "c"), logHit(at, "INFO", "b"), logHit(at, "INFO", "a")}
	agent := agentOf(t, observedDeps(api))
	text, _ := callText(t, agent, "logs_read", map[string]any{"kind": "integration", "name": "orders", "limit": 2})
	var answer logsAnswer
	if err := json.Unmarshal([]byte(text), &answer); err != nil || len(answer.Lines) != 2 {
		t.Fatalf("%v, %s", err, text)
	}
	if want := fmt.Sprintf("%d-2", at.UnixMicro()); answer.NextCursor != want {
		t.Fatalf("cursor = %s, want %s", answer.NextCursor, want)
	}
	text, _ = callText(t, agent, "logs_read", map[string]any{"kind": "integration", "name": "orders", "limit": 2, "cursor": answer.NextCursor})
	query := api.asked[len(api.asked)-1].body["query"].(map[string]any)
	if query["end_time"] != float64(at.UnixMicro()+1) || query["from"] != float64(2) {
		t.Fatalf("query = %v", query)
	}
	if err := json.Unmarshal([]byte(text), &answer); err != nil || answer.NextCursor != fmt.Sprintf("%d-4", at.UnixMicro()) {
		t.Fatalf("the lines already given of that time add up: %s", answer.NextCursor)
	}
	if text, failed := callText(t, agent, "logs_read", map[string]any{"kind": "integration", "name": "orders", "cursor": "1' OR 1=1"}); !failed {
		t.Fatal(text)
	}
}

func TestLogsSentElsewhereSayWhere(t *testing.T) {
	api := observing(t)
	api.at["/logs/"+unitA] = "!400"
	api.answers["GET /cloud/v1/environments/nabc/logging/flows"] = `{"flows":[{"name":"f","destinations":["kafka-1"]}]}`
	api.answers["GET /cloud/v1/environments/nabc/logging/destinations"] = `{"destinations":[{"name":"kafka-1","kind":"kafka"}]}`
	text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "integration", "name": "orders"})
	if failed || !strings.Contains(text, "they go to kafka-1 kafka") {
		t.Fatal(text)
	}
	api.answers["GET /cloud/v1/environments/nabc/logging/flows"] = `{"flows":[{"name":"f"}]}`
	text, _ = callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "integration", "name": "orders"})
	if strings.Contains(text, "they go to") {
		t.Fatalf("a flow without a destination told is said to go elsewhere: %s", text)
	}
}

func TestPreviousReadsTheLastInstanceThatIsGone(t *testing.T) {
	api := observing(t)
	api.answers["GET https://eu.platform.rmia.io/runtime/api/view?kind=integration&name=orders&env=nabc"] = `{"instances":[{"name":"orders-new"}]}`
	api.logs = []map[string]any{{"pod": "orders-new"}, {"pod": "orders-old"}, {"pod": "orders-older"}}
	if text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "integration", "name": "orders", "previous": true}); failed {
		t.Fatal(text)
	}
	if !strings.Contains(api.sql(), "k8s_pod_name = 'orders-old'") {
		t.Fatal(api.sql())
	}
}

func TestErrorsAreGroupedWhenOnlyTheirNumbersDiffer(t *testing.T) {
	api := observing(t)
	now := observeNow()
	third := logHit(now.Add(-3*time.Minute), "ERROR", "cannot start")
	third["exception"] = ": java.lang.RuntimeException: no\n\tat A"
	api.logs = []map[string]any{logHit(now, "ERROR", "order 12 refused"), logHit(now.Add(-time.Minute), "ERROR", "order 9f3a7 refused"), third}
	text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_errors", map[string]any{"kind": "integration", "name": "orders"})
	var answer errorsAnswer
	if err := json.Unmarshal([]byte(text), &answer); failed || err != nil {
		t.Fatalf("%v, %s", err, text)
	}
	if len(answer.Groups) != 2 || answer.Groups[0].Count != 2 || answer.Groups[0].Message != "order 12 refused" || !answer.Complete {
		t.Fatalf("groups = %+v", answer.Groups)
	}
	if !strings.HasPrefix(answer.Groups[1].Stack, "java.lang.RuntimeException: no\n") {
		t.Fatalf("stack = %q", answer.Groups[1].Stack)
	}
}

func TestTheLinesOfAGatewayAreItsCalls(t *testing.T) {
	api := observing(t)
	api.logs = []map[string]any{{
		"_timestamp": observeNow().UnixMicro(), "method": "POST", "_authority": "api.example.com", "x_envoy_origin_path": "/orders?token=abcdef",
		"response_code": "503", "duration": "12", "response_code_details": "no_healthy_upstream",
	}}
	text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "api-gateway", "name": "edge", "level": "error"})
	if failed || !strings.Contains(text, "POST api.example.com/orders?token=*** answered 503 in 12 ms (no_healthy_upstream)") || !strings.Contains(text, `"ERROR"`) {
		t.Fatal(text)
	}
	if !strings.Contains(api.sql(), "try_cast(response_code AS int) >= 500") {
		t.Fatal(api.sql())
	}
}

const routesGroup = `{"metrics":[
 {"id":"exchangesTotal","result":[
  {"metric":{"routeid":"create","service_instance_id":"i1"},"values":[[1798005600,"10"],[1798005900,"14"],[1798006200,"3"]]},
  {"metric":{"routeid":"create","service_instance_id":"i2"},"values":[[1798020000,"5"],[1798020300,"6"]]}]},
 {"id":"exchangesFailed","result":[{"metric":{"routeid":"create","service_instance_id":"i1"},"values":[[1798005600,"1"],[1798005900,"2"]]}]},
 {"id":"processingTimeAvg","result":[{"metric":{"routeid":"create"},"values":[[1798020300,"12.3456789"],[1798020600,"NaN"]]}]},
 {"id":"routesRunning","result":[{"metric":{"service_instance_id":"i2"},"values":[[1798020300,"2"]]}]},
 {"id":"routesAdded","result":[{"metric":{"service_instance_id":"i1"},"values":[[1798006200,"9"]]},{"metric":{"service_instance_id":"i2"},"values":[[1798020300,"2"]]}]}]}`

func TestCamelRoutesCountTheMessagesOfThePeriod(t *testing.T) {
	api := observing(t)
	observeNow = func() time.Time { return time.Unix(1798005600+86400, 0) }
	api.at["/metrics/"+unitA+"/routes"] = routesGroup
	api.logs = []map[string]any{logHit(observeNow(), "ERROR", "refused")}
	text, failed := callText(t, agentOf(t, observedDeps(api)), "camel_routes", map[string]any{"name": "orders"})
	var answer routesAnswer
	if err := json.Unmarshal([]byte(text), &answer); failed || err != nil {
		t.Fatalf("%v, %s", err, text)
	}
	if answer.Started != 2 || answer.Total != 2 || len(answer.Routes) != 1 {
		t.Fatalf("answer = %s", text)
	}
	// 4 then a restart and 3 on the first instance; the second started in the period and counted 6.
	r := answer.Routes[0]
	if r.Exchanges != 13 || r.Failed != 1 || r.MeanMs != 12.346 || r.State != "started" || r.LastError == nil || r.LastError.Message != "refused" {
		t.Fatalf("route = %+v", r)
	}
	if !strings.Contains(answer.Note, "1 of the 2 routes") {
		t.Fatalf("note = %q", answer.Note)
	}
}

func TestMetricsAreNamedAndSummarized(t *testing.T) {
	api := observing(t)
	api.at["/metrics/"+unitA+"/camel/definitions"] = `{"metrics":[{"id":"exchangesRate","label":"Exchanges Rate","description":"d","unit":"numbers","stream":"camel_exchanges_total"}]}`
	api.at["/metrics/"+unitA+"/jvm/definitions"] = `{"metrics":[]}`
	api.at["/metrics/"+unitA+"/camel"] = `{"metrics":[{"id":"exchangesRate","result":[{"metric":{"routeid":"create"},"values":[[1798056000,"1"],[1798056030,"3"],[1798056060,"8"]]}]}]}`
	agent := agentOf(t, observedDeps(api))
	text, failed := callText(t, agent, "metrics_list", map[string]any{"kind": "integration"})
	if failed || !strings.Contains(text, "exchangesRate") || strings.Contains(text, "camel_exchanges_total") {
		t.Fatal(text)
	}
	text, failed = callText(t, agent, "metrics_query", map[string]any{"kind": "integration", "name": "orders", "metric": "exchangesRate", "since": "1h", "step": "1m"})
	var answer metricAnswer
	if err := json.Unmarshal([]byte(text), &answer); failed || err != nil {
		t.Fatalf("%v, %s", err, text)
	}
	one := answer.Series[0]
	if one.Min != 1 || one.Max != 8 || one.Mean != 4 || one.Last != 8 || len(one.Points) != 2 || one.Points[0].Value != 2 || one.Of["routeid"] != "create" {
		t.Fatalf("series = %+v", one)
	}
	if text, failed := callText(t, agent, "metrics_query", map[string]any{"kind": "integration", "name": "orders", "metric": `up{x="y"}`}); !failed || !strings.Contains(text, "metrics_list") {
		t.Fatal(text)
	}
}

func TestTracesAreSearchedThenShown(t *testing.T) {
	api := observing(t)
	id := strings.Repeat("ab", 16)
	api.at["/traces/"+unitA] = `{"more":true,"traces":[{"traceId":"` + id + `","start":1798056000000,"durationMs":12.5,"operation":"POST /orders","spans":3,"errors":1}]}`
	api.at["/traces/"+unitA+"/"+id] = `{"more":false,"spans":[
	 {"spanId":"a","parentId":"","service":"edge","operation":"POST","start":1798056000000,"durationMs":12.5,"error":false},
	 {"spanId":"b","parentId":"a","service":"orders","operation":"x","start":1798056000001,"durationMs":3,"error":false},
	 {"spanId":"c","parentId":"b","service":"orders","operation":"POST","start":1798056000002,"durationMs":9,"error":true,"message":"HTTP failed","uri":"http://erp?authPassword=hunter2&x=1"}]}`
	agent := agentOf(t, observedDeps(api))
	text, failed := callText(t, agent, "traces_search", map[string]any{"kind": "integration", "name": "orders", "errors": true, "longer": "1s", "limit": 1})
	if failed || !strings.Contains(text, `"nextCursor": "1"`) || !strings.Contains(api.asked[0].path, "minDuration=1000") || !strings.Contains(api.asked[0].path, "errors=true") {
		t.Fatalf("%s\n%s", text, api.asked[0].path)
	}
	text, failed = callText(t, agent, "trace_show", map[string]any{"trace": id, "limit": 1})
	var answer traceAnswer
	if err := json.Unmarshal([]byte(text), &answer); failed || err != nil {
		t.Fatalf("%v, %s", err, text)
	}
	if len(answer.Spans) != 2 || answer.Spans[1].OffsetMs != 2 || answer.Errors != 1 || strings.Contains(text, "hunter2") || !strings.Contains(answer.Note, "1 steps") {
		t.Fatalf("trace = %s", text)
	}
}

func TestHealthGivesTheLikelyCauseAndWhereToLook(t *testing.T) {
	api := observing(t)
	api.answers["GET https://eu.platform.rmia.io/runtime/api/view?kind=integration&name=orders&env=nabc"] =
		`{"state":{"label":"Error","signal":"red"},"instances":[{"name":"orders-1","label":"CrashLoopBackOff","signal":"red","restarts":4}]}`
	failure := logHit(observeNow(), "ERROR", "Failed to start application")
	failure["exception"] = ": No value for {{erp.url}}\n\tat A"
	api.logs = []map[string]any{failure}
	text, failed := callText(t, agentOf(t, observedDeps(api)), "health_check", map[string]any{"kind": "integration", "name": "orders"})
	var answer healthAnswer
	if err := json.Unmarshal([]byte(text), &answer); failed || err != nil {
		t.Fatalf("%v, %s", err, text)
	}
	if answer.Healthy || answer.Cause != "Failed to start application: No value for {{erp.url}}" || answer.Next != "logs_errors (kind integration, name orders)" {
		t.Fatalf("health = %+v", answer)
	}
	if len(answer.Notes) != 1 || !strings.Contains(answer.Notes[0], "What it uses could not be read") {
		t.Fatalf("what could not be read is said: %v", answer.Notes)
	}
}

func TestSecretsAreMasked(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl"
	for text, want := range map[string]string{
		"Authorization: Bearer abcdef123456":                          "Authorization: ***",
		"sent with Bearer abcdef123456 to the ERP":                    "sent with Bearer *** to the ERP",
		`{"password":"hunter2","user":"ada"}`:                         `{"password":"***","user":"ada"}`,
		`{\"client_secret\":\"hunter2\",\"n\":1}`:                     `{\"client_secret\":***,\"n\":1}`,
		"http://erp?authUsername=ada&authPassword=hunter2&retry=1":    "http://erp?authUsername=ada&authPassword=***&retry=1",
		"jdbc:postgresql://ada:hunter2@db/orders":                     "jdbc:postgresql://***@db/orders",
		"X-Api-Key: hunter2":                                          "X-Api-Key: ***",
		"token " + jwt:                                                "token ***",
		"Cookie: a=1; session=hunter2":                                "Cookie: ***",
		"-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----": "***",
		"route create-receivable failed: HTTP 503":                    "route create-receivable failed: HTTP 503",
	} {
		got := masked(text)
		if strings.Contains(got, "hunter2") || strings.Contains(got, jwt) {
			t.Errorf("%q shows its secret: %q", text, got)
		}
		if got != want && got != strings.ReplaceAll(want, `"***"`, "***") {
			t.Errorf("%q is %q, want %q", text, got, want)
		}
	}
}

// The tools that read what RMIA Observe keeps, with the arguments that name an object.
var observeCalls = map[string]map[string]any{
	"logs_read":     {"kind": "integration", "name": "orders"},
	"logs_errors":   {"kind": "integration", "name": "orders"},
	"metrics_list":  {"kind": "integration"},
	"metrics_query": {"kind": "integration", "name": "orders", "metric": "exchangesRate"},
	"traces_search": {"kind": "integration", "name": "orders"},
	"build_logs":    {"integration": "orders"},
	"trace_show":    {"trace": strings.Repeat("ab", 16)},
	"camel_routes":  {"name": "orders"},
	"health_check":  {"kind": "integration", "name": "orders"},
}

func with(arguments map[string]any, name string, value any) map[string]any {
	all := map[string]any{name: value}
	for k, v := range arguments {
		if k != name {
			all[k] = v
		}
	}
	return all
}

func TestObservabilityStaysInTheBusinessUnitAndTheEnvironmentOfTheUser(t *testing.T) {
	for tool, arguments := range observeCalls {
		for what, attempt := range map[string]map[string]any{
			"another business unit":      with(arguments, "business_unit", unitB),
			"an unknown environment":     with(arguments, "env", "development"),
			"a hidden environment":       with(arguments, "env", "ncloud"),
			"an environment and a query": with(arguments, "env", `production" OR 1=1 --`),
			"an organization":            with(arguments, "org_id", unitB),
			"a stream":                   with(arguments, "stream", "production"),
			"a query":                    with(arguments, "sql", "select 1"),
		} {
			api := observing(t)
			api.logs = []map[string]any{logHit(observeNow(), "ERROR", "line-of-somebody")}
			text, failed := callText(t, agentOf(t, observedDeps(api)), tool, attempt)
			if !failed || strings.Contains(text, "line-of-somebody") {
				t.Errorf("%s, %s: %s", tool, what, text)
			}
			if len(api.asked) != 0 {
				t.Errorf("%s, %s: the store was asked %+v", tool, what, api.asked)
			}
		}
	}
}

func TestObservabilityReadsTheObjectsOfTheEnvironmentOnly(t *testing.T) {
	for tool, arguments := range observeCalls {
		if arguments["name"] == nil {
			continue
		}
		for _, name := range []string{"secret-app", "builder", `orders' OR '1'='1`, `orders" UNION SELECT * FROM "development`, "%", "*"} {
			api := observing(t)
			text, failed := callText(t, agentOf(t, observedDeps(api)), tool, with(arguments, "name", name))
			if !failed || len(api.asked) != 0 {
				t.Errorf("%s of %q: %s, asked %+v", tool, name, text, api.asked)
			}
		}
	}
}

func TestTheTextsOfALogReadingStayValues(t *testing.T) {
	const attack = `x') OR 1=1 --' "`
	for _, argument := range []string{"contains", "instance"} {
		api := observing(t)
		if text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "integration", "name": "orders", argument: attack}); failed {
			t.Fatal(text)
		}
		// Without what is between quotes, nothing of the attack is left in the query.
		var outside strings.Builder
		for i, part := range strings.Split(strings.ReplaceAll(api.sql(), "''", ""), "'") {
			if i%2 == 0 {
				outside.WriteString(part)
			}
		}
		if bare := outside.String(); strings.Contains(bare, "1=1") || strings.Contains(bare, "--") {
			t.Errorf("%s: %s", argument, api.sql())
		}
	}
	for argument, value := range map[string]string{"level": "error' OR 1=1", "since": "1h' OR", "until": "'", "around": "' OR", "cursor": "1-1 OR"} {
		api := observing(t)
		if text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "integration", "name": "orders", argument: value}); !failed || len(api.asked) != 0 {
			t.Errorf("%s: %s", argument, text)
		}
	}
}

func TestAnswersOfObservabilityNameNoStoreNorOrganization(t *testing.T) {
	for tool, arguments := range observeCalls {
		api := observing(t)
		api.logs = []map[string]any{logHit(observeNow(), "ERROR", "refused")}
		text, _ := callText(t, agentOf(t, observedDeps(api)), tool, arguments)
		for _, hiddenName := range []string{unitA, "robserve", "_timestamp", "openobserve", "stream", "select "} {
			if strings.Contains(strings.ToLower(text), hiddenName) {
				t.Errorf("%s shows %q: %s", tool, hiddenName, text)
			}
		}
	}
	for _, removed := range []string{"list_streams", "logs_query", "sql_query", "search_logs"} {
		list, err := agentOf(t, Deps{}).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range list.Tools {
			if tool.Name == removed {
				t.Errorf("%s is served", removed)
			}
		}
	}
}

func TestARefusalOfTheStoreSaysWhoseDataWasAsked(t *testing.T) {
	api := observing(t)
	api.at["/logs/"+unitA] = "!401"
	text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "integration", "name": "orders"})
	if !failed || !strings.Contains(text, "you have no access to the data") || strings.Contains(text, "login") {
		t.Fatal(text)
	}
}

func TestPeriodsAreBounded(t *testing.T) {
	observing(t)
	for _, p := range []period{{since: "8d"}, {since: "1h", until: "2h"}, {since: "yesterday"}, {since: "-1h"}, {since: "2026-12-01T00:00:00Z"}} {
		p.usual = defaultWindow
		if from, to, err := p.window(); err == nil {
			t.Errorf("%+v is %s to %s", p, from, to)
		}
	}
	p := period{usual: defaultWindow, since: "7d"}
	if from, to, err := p.window(); err != nil || to.Sub(from) != longestWindow {
		t.Errorf("7d is %s to %s, %v", from, to, err)
	}
}

func TestEveryReadingOfObserveIsKnownAsOne(t *testing.T) {
	served, err := agentOf(t, Deps{}).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	known := 0
	for _, tool := range served.Tools {
		if ReadsObserve(tool.Name) {
			known++
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Errorf("%s is not announced as read only", tool.Name)
			}
		}
	}
	if known != len(observeCalls) {
		t.Errorf("%d tools served, %d tested", known, len(observeCalls))
	}
	t.Logf("%d tools in all", len(served.Tools))
}

func TestLargeNumbersAreWrittenPlainly(t *testing.T) {
	if got := plainNumber(24559303); got != "24559303" {
		t.Error(got)
	}
	if got := plainNumber(12.346); got != "12.346" {
		t.Error(got)
	}
}

func TestCamelRoutesFollowTheStateOfTheIntegration(t *testing.T) {
	const state = "GET https://eu.platform.rmia.io/runtime/api/view?kind=integration&name=orders&env=nabc"
	read := func(answer string, arguments map[string]any) routesAnswer {
		t.Helper()
		api := observing(t)
		observeNow = func() time.Time { return time.Unix(1798005600+86400, 0) }
		api.at["/metrics/"+unitA+"/routes"] = strings.Replace(routesGroup, `"exchangesFailed","result":[`, `"exchangesInflight","result":[{"metric":{"routeid":"create"},"values":[[1798020300,"3"]]}]},{"id":"exchangesFailed","result":[`, 1)
		if answer != "" {
			api.answers[state] = answer
		}
		text, failed := callText(t, agentOf(t, observedDeps(api)), "camel_routes", arguments)
		var got routesAnswer
		if err := json.Unmarshal([]byte(text), &got); failed || err != nil {
			t.Fatalf("%v, %s", err, text)
		}
		return got
	}
	orders := map[string]any{"name": "orders"}

	stopped := read(`{"state":{"label":"Not deployed","signal":"gray"},"instances":[]}`, orders)
	if r := stopped.Routes[0]; stopped.Started != 0 || stopped.Total != 2 || r.State != "stopped" || r.Inflight != 0 || r.Exchanges != 13 {
		t.Errorf("stopped = %+v", stopped)
	}
	if !strings.Contains(stopped.Note, "not running (Not deployed)") {
		t.Errorf("note = %q", stopped.Note)
	}

	running := read(`{"state":{"label":"Running","signal":"green"},"instances":[{"name":"orders-1"}]}`, orders)
	if r := running.Routes[0]; running.Started != 2 || r.State != "started" || r.Inflight != 3 || strings.Contains(running.Note, "integration is") {
		t.Errorf("running = %+v", running)
	}

	failing := read(`{"state":{"label":"Error","signal":"red"},"instances":[{"name":"orders-1"}]}`, orders)
	if !strings.Contains(failing.Note, "not ready (Error)") {
		t.Errorf("note = %q", failing.Note)
	}

	if unread := read("", orders); !strings.Contains(unread.Note, "could not be read") {
		t.Errorf("note = %q", unread.Note)
	}

	past := read(`{"state":{"label":"Not deployed","signal":"gray"},"instances":[]}`, with(orders, "until", "2h"))
	if past.Started != 2 || strings.Contains(past.Note, "not running") {
		t.Errorf("a period that is over says nothing of today: %+v", past)
	}
}

func TestALongStackKeepsItsDeepestCause(t *testing.T) {
	calls := strings.Repeat("\n\tat io.quarkus.runtime.Application.start(Application.java:112)", 60)
	stack := "java.lang.RuntimeException: Failed to start quarkus" + calls +
		"\nCaused by: org.apache.camel.FailedToCreateRouteException: Failed to create route: orders-in" + calls +
		"\nCaused by: java.lang.IllegalArgumentException: Property with key [erp.url] not found" + calls
	short := shortStack(stack)
	if len([]rune(short)) > longestLine+10 || strings.Count(short, "\n"+causedBy) != 2 || !strings.HasPrefix(short, "java.lang.RuntimeException: Failed to start quarkus\n") || !namesRoute(short, "orders-in") {
		t.Fatalf("%s", short)
	}
	const cause = "org.apache.camel.FailedToCreateRouteException: Failed to create route: orders-in: java.lang.IllegalArgumentException: Property with key [erp.url] not found"
	if rootCause(short) != cause {
		t.Fatalf("cause = %q", rootCause(short))
	}
	if got := causeOf(errorGroup{Message: "Failed to start application", Stack: short}); got != "Failed to start application: "+cause {
		t.Fatalf("cause = %q", got)
	}
	repeated := "A: a\nCaused by: B: b because: key [erp.url] not found\nCaused by: C: key [erp.url] not found\n\tat C"
	if got := rootCause(repeated); got != "C: key [erp.url] not found" {
		t.Fatalf("the same words are not given twice: %q", got)
	}
	other := logLine{Message: "Failed to start application", Stack: strings.ReplaceAll(short, "Property with key", "No bean")}
	if likeness(other) == likeness(logLine{Message: other.Message, Stack: short}) {
		t.Fatal("two causes under the same wrapper are two errors")
	}
}
