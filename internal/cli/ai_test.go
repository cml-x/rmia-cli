package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

const (
	aiGatewayStates  = `{"applications":[{"name":"g1","alias":"Assistants","components":[{"name":"assistants","type":"ai-gateway"}]}]}`
	aiModelStates    = `{"applications":[{"name":"m1","alias":"chat","components":[{"name":"chat","type":"ai-route"}]}]}`
	aiProviderStates = `{"applications":[{"name":"p1","alias":"openai","components":[{"name":"openai","type":"ai-provider"}]}]}`
	aiListenersPath  = "/platform/v1/ai-gateways/g1/envs/nabc/components/assistants/capacities/listeners"
)

func routerAPI(change map[string]string) *fakeAPI {
	answers := map[string]string{
		"GET /cloud/v1/environments":                              envList,
		"GET /cloud/v1/targets":                                   `{"targets":[{"name":"ntgt","cluster":{"clusterName":"eu-west-1","namespace":"prod-ns"}}]}`,
		"GET /platform/v1/ai-gateways/envs/nabc/states":           aiGatewayStates,
		"GET /platform/v1/ai-models/envs/nabc/states":             aiModelStates,
		"GET /platform/v1/ai-providers/envs/nabc/states":          aiProviderStates,
		"GET /platform/v1/ai-gateways/g1/components/assistants":   `{"componentType":"ai-gateway","properties":{"serviceType":"internal"}}`,
		"GET " + aiListenersPath:                                  `{"capacity":"listeners","enabled":false,"settings":{}}`,
		"GET /secret/v1/project/configs?template=tls-certificate": `{"configs":[]}`,
		"GET /secret/v1/project/distributions":                    `{"distributions":[]}`,
	}
	for key, value := range change {
		answers[key] = value
	}
	return &fakeAPI{answers: answers}
}

func TestAModelIsCreatedInItsCollection(t *testing.T) {
	api := routerAPI(map[string]string{"POST /platform/v1/ai-models/create": `{"application":"m9","component":"chat"}`})
	out, err := runWith(t, depsWith(inProd(), api), "ai", "model", "create", "chat", "--set", "gateway=assistants", "--set", "model=chat")
	if err != nil {
		t.Fatal(err)
	}
	sent := api.last("POST")
	settings, _ := sent.body["properties"].(map[string]any)
	if sent.path != "/platform/v1/ai-models/create" || sent.body["name"] != "chat" || settings["gateway"] != "assistants" {
		t.Errorf("sent = %+v", sent)
	}
	if !strings.Contains(out, "rmia ai model apply m9") {
		t.Errorf("out = %s", out)
	}
}

func TestAnObjectOfAgentRouterNeedsAName(t *testing.T) {
	for _, k := range aiKinds {
		if k.generated {
			continue
		}
		api := routerAPI(nil)
		if _, err := runWith(t, depsWith(inProd(), api), "ai", k.command, "create"); err == nil || !strings.Contains(err.Error(), "give the name of the "+k.one) || api.last("POST").path != "" {
			t.Errorf("%s: %v", k.command, err)
		}
	}
}

func TestModelsAreListedByTheirGateway(t *testing.T) {
	const path = "/platform/v1/ai-models/envs/nabc/states?labels=ai-manager%2Fgateway%3Dassistants"
	api := routerAPI(map[string]string{"GET " + path: aiModelStates})
	if out, err := runWith(t, depsWith(inProd(), api), "ai", "model", "list", "--gateway", "assistants"); err != nil || api.last("GET").path != path || !strings.Contains(out, "chat") {
		t.Fatalf("%v, get = %s, out = %s", err, api.last("GET").path, out)
	}
}

func TestSetKeepsTheLabelOfTheGatewayInStep(t *testing.T) {
	const path = "/platform/v1/ai-models/m1/components/chat"
	api := routerAPI(map[string]string{"GET " + path: `{"componentType":"ai-route","labels":{"team":"a","ai-manager/gateway":"former"},"properties":{"gateway":"former","model":"chat"}}`})
	if _, err := runWith(t, depsWith(inProd(), api), "ai", "model", "set", "chat", "--set", "gateway=assistants"); err != nil {
		t.Fatal(err)
	}
	labels, _ := api.last("PUT").body["labels"].(map[string]any)
	if len(labels) != 2 || labels["team"] != "a" || labels[gatewayLabel] != "assistants" {
		t.Errorf("labels = %+v", labels)
	}

	api = routerAPI(map[string]string{"GET /platform/v1/ai-providers/p1/components/openai": `{"componentType":"ai-provider","properties":{}}`})
	if _, err := runWith(t, depsWith(inProd(), api), "ai", "provider", "set", "openai", "--set", "port=443"); err != nil {
		t.Fatal(err)
	}
	if _, sent := api.last("PUT").body["labels"]; sent {
		t.Error("the labels of a provider are sent, which replaces them")
	}
}

func TestDeletingAProviderNamesTheModelsLeftWithoutIt(t *testing.T) {
	const dependents = "GET /platform/v1/ai-providers/p1/envs/nabc/dependents"
	for name, c := range map[string]struct{ answer, says string }{
		"a model names it":        {`{"dependents":[{"name":"chat","type":"ai-route"}]}`, "Still named in nabc by: chat (ai-route)"},
		"nothing could be read":   {"!503 unavailable", "could not be read"},
		"nothing names it at all": {`{"dependents":[]}`, "openai deleted"},
	} {
		api := routerAPI(map[string]string{dependents: c.answer})
		out, err := runWith(t, depsWith(inProd(), api), "ai", "provider", "delete", "openai", "--yes")
		if err != nil || !strings.Contains(out, c.says) || api.last("POST").path != "/platform/v1/ai-providers/p1/remove" {
			t.Errorf("%s: %v, out = %s", name, err, out)
		}
	}
}

func TestTheFirstAccessPointOfAnAIGatewayStays(t *testing.T) {
	for name, listeners := range map[string]string{
		"another first": `[{"name":"https","protocol":"HTTPS","port":443},{"name":"http","protocol":"HTTP","port":80}]`,
		"another port":  `[{"name":"http","protocol":"HTTP","port":8080}]`,
		"none":          `[]`,
	} {
		api := routerAPI(nil)
		_, err := runWith(t, depsWith(inProd(), api), "ai", "gateway", "capacity", "set", "assistants", "listeners", "--set", "listeners="+listeners)
		if err == nil || !strings.Contains(err.Error(), "stays the one it is made with") || api.last("PUT").path != "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	api := routerAPI(nil)
	if _, err := runWith(t, depsWith(inProd(), api), "ai", "gateway", "capacity", "set", "assistants", "listeners", "--set", `listeners=[{"name":"http","protocol":"HTTP","port":80}]`); err != nil || api.last("PUT").path != aiListenersPath {
		t.Errorf("%v, put = %+v", err, api.last("PUT"))
	}
	api = routerAPI(map[string]string{"GET " + aiListenersPath: `{"enabled":true,"settings":{"listeners":[{"name":"web","protocol":"HTTP","port":8080}]}}`})
	if _, err := runWith(t, depsWith(inProd(), api), "ai", "gateway", "listener", "add", "assistants", "--protocol", "TCP"); err == nil || api.last("PUT").path != "" {
		t.Errorf("added to a list that is left aside: %v", err)
	}
}

func TestAnAgentIsToldThatTheNameOfAGatewayIsGenerated(t *testing.T) {
	api := routerAPI(nil)
	agent := agentOf(t, depsWith(inProd(), api))
	text, failed := callText(t, agent, "resource_create", map[string]any{"kind": "ai-gateway", "name": "assistants"})
	if !failed || !strings.Contains(text, "generated") || !strings.Contains(text, "alias") || api.last("POST").path != "" {
		t.Errorf("failed = %v, %s", failed, text)
	}
	if text, failed = callText(t, agent, "resource_create", map[string]any{"kind": "ai-gateway", "alias": "Assistants"}); failed || api.last("POST").body["alias"] != "Assistants" {
		t.Errorf("failed = %v, %s", failed, text)
	}
}

func TestTheListenerToolsServeBothGateways(t *testing.T) {
	api := routerAPI(nil)
	agent := agentOf(t, depsWith(inProd(), api))
	text, failed := callText(t, agent, "gateway_listener_add", map[string]any{"kind": "ai-gateway", "gateway": "assistants", "protocol": "TCP"})
	if failed || !strings.Contains(text, "resource_apply (kind ai-gateway, name assistants)") {
		t.Fatal(text)
	}
	put := api.last("PUT")
	listeners := put.body["properties"].(map[string]any)["listeners"].([]any)
	if put.path != aiListenersPath || len(listeners) != 2 || listeners[0].(map[string]any)["name"] != "http" {
		t.Errorf("put = %+v", put)
	}
	text, failed = callText(t, agent, "gateway_listener_list", map[string]any{"kind": "ai-gateway", "gateway": "assistants"})
	if failed || strings.Contains(text, "parentRefs") {
		t.Errorf("list = %s", text)
	}

	list, err := agent.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range list.Tools {
		if !strings.HasPrefix(tool.Name, "gateway_listener_") {
			continue
		}
		found++
		data, _ := json.Marshal(tool.InputSchema)
		var schema struct {
			Required   []string
			Properties map[string]struct{ Default string }
		}
		if err := json.Unmarshal(data, &schema); err != nil || schema.Properties["kind"].Default != "api-gateway" || strings.Contains(strings.Join(schema.Required, " "), "kind") {
			t.Errorf("%s: %v, schema = %s", tool.Name, err, data)
		}
	}
	if found != 3 {
		t.Errorf("%d listener tools", found)
	}
}

func TestTheKindsOfEachToolAreThoseOfTheirCommands(t *testing.T) {
	values := func(kinds []string) string { return strings.Join(kinds, " ") }
	for name, c := range map[string]struct {
		got  []string
		want string
	}{
		"groups":   {memberValues(mcpGroupKinds), "integration-group api-group"},
		"observed": {memberValues(mcpObservedKinds), "integration api-gateway stream-cluster ai-gateway"},
		"traced":   {memberValues(mcpTracedKinds), "integration api-gateway ai-gateway"},
		"scaled":   {memberValues(mcpScaledKinds), "integration api-gateway api-auth-gateway stream-cluster ai-gateway"},
		"gateways": {memberValues(mcpGatewayKinds), "api-gateway ai-gateway"},
	} {
		if values(c.got) != c.want {
			t.Errorf("%s = %s, want %s", name, values(c.got), c.want)
		}
	}
	if len(mcpPlainKinds) != len(partKinds()) || len(mcpKinds) != len(objectKinds()) {
		t.Errorf("%d plain kinds, %d kinds", len(mcpPlainKinds), len(mcpKinds))
	}
}

func TestTheLinesOfAnAIGatewaySayTheModelOrTheTool(t *testing.T) {
	line := func(more map[string]any) map[string]any {
		hit := map[string]any{
			"_timestamp": observeNow().UnixMicro(), "method": "POST", "_authority": "ai.example.com", "x_envoy_origin_path": "/v1/chat/completions",
			"response_code": "200", "duration": "12", "gen_ai_request_model": "-", "gen_ai_backend": "-", "mcp_backend": "-", "mcp_tool_name": "-",
			"gen_ai_usage_input_tokens": "-", "gen_ai_usage_output_tokens": "-",
		}
		for key, value := range more {
			hit[key] = value
		}
		return hit
	}
	api := observing(t)
	api.answers["GET /platform/v1/ai-gateways/envs/nabc/states"] = aiGatewayStates
	api.logs = []map[string]any{
		line(map[string]any{"gen_ai_request_model": "chat", "gen_ai_backend": "prod-ns/openai", "gen_ai_usage_input_tokens": "14", "gen_ai_usage_output_tokens": "50"}),
		line(map[string]any{"mcp_backend": "erp", "mcp_tool_name": "find_order"}),
		line(nil),
	}
	text, failed := callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "ai-gateway", "name": "assistants", "contains": "chat"})
	if failed {
		t.Fatal(text)
	}
	for _, want := range []string{"in 12 ms, model chat from openai, tokens 14 in, 50 out\"", "in 12 ms, tool server erp, tool find_order\"", "in 12 ms\""} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %s", want, text)
		}
	}
	if strings.Contains(text, "prod-ns") {
		t.Errorf("the place of the provider is shown: %s", text)
	}
	if sql := api.sql(); !strings.Contains(sql, "service_name = 'assistants'") || !strings.Contains(sql, "coalesce(gen_ai_request_model, '')") {
		t.Error(sql)
	}
	_, _ = callText(t, agentOf(t, observedDeps(api)), "logs_read", map[string]any{"kind": "api-gateway", "name": "edge", "contains": "chat"})
	if strings.Contains(api.sql(), "gen_ai") {
		t.Error("an API gateway has no such field: " + api.sql())
	}
}

func TestTheSizeOfAnAIGateway(t *testing.T) {
	const base = "/platform/v1/ai-gateways/g1/envs/nabc/components/assistants/capacities"
	api := routerAPI(map[string]string{"GET " + base: `{"capacities":[{"capacity":"proxy-resources","enabled":true,"settings":{"limitCPU":"1"}},{"capacity":"proxy-autoscale","enabled":false}]}`})
	if _, err := runWith(t, depsWith(inProd(), api), "ai", "gateway", "scale", "assistants", "--instances", "3", "--cpu", "250m"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		base + "/proxy-resources": `{"limitCPU":"1","requestCPU":"250m"}`,
		base + "/proxy-autoscale": `{"replicas":3}`,
	}
	for _, call := range api.calls {
		if call.method != "PUT" {
			continue
		}
		if sent, _ := json.Marshal(call.body["properties"]); string(sent) != want[call.path] {
			t.Errorf("%s %s", call.path, sent)
		}
		delete(want, call.path)
	}
	if len(want) != 0 {
		t.Errorf("not written: %v", want)
	}
}

func memberValues(members []mcpserver.Member) []string {
	values := make([]string, len(members))
	for i, m := range members {
		values[i] = m.Value
	}
	return values
}
