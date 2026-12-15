package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

// hostedAgentOf connects a client to the server of many callers, as the hosted server builds it.
func hostedAgentOf(t *testing.T, d Deps) *mcp.ClientSession {
	t.Helper()
	server, err := NewSharedMCPServer("test", mcpserver.Hosted, func(context.Context, *mcp.CallToolRequest) (Deps, error) { return d, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callText(t *testing.T, agent *mcp.ClientSession, name string, arguments map[string]any) (string, bool) {
	t.Helper()
	result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	return textOf(t, result), result.IsError
}

func TestMCPNamesTheArgumentsOfTheToolNotTheOptions(t *testing.T) {
	agent := agentOf(t, depsWith(inBusinessUnit(nil), &fakeAPI{}))
	text, failed := callText(t, agent, "service_status", map[string]any{"service": "logging"})
	if !failed || !strings.Contains(text, "give env") || strings.Contains(text, "--env") {
		t.Fatalf("answer = %q", text)
	}
	if !strings.Contains(text, "rmia set-env") {
		t.Fatalf("on the machine of the user, rmia set-env is still the way: %q", text)
	}
}

func TestHostedMCPDoesNotSendTheCallerToSetBuNorSetEnv(t *testing.T) {
	agent := hostedAgentOf(t, depsWith(&memContext{}, &fakeAPI{}))
	text, failed := callText(t, agent, "resource_list", map[string]any{"kind": "integration"})
	if !failed || text != "no business unit chosen: give business_unit" {
		t.Fatalf("answer = %q", text)
	}

	agent = hostedAgentOf(t, depsWith(inBusinessUnit(nil), &fakeAPI{}))
	text, failed = callText(t, agent, "service_status", map[string]any{"service": "logging"})
	if !failed || text != "no environment chosen: give env" {
		t.Fatalf("answer = %q", text)
	}

	signedIn := depsWith(&memContext{}, &fakeAPI{})
	signedIn.Credentials = &memCreds{}
	text, _ = callText(t, hostedAgentOf(t, signedIn), "whoami", nil)
	if strings.Contains(text, "rmia set-") || !strings.Contains(text, "give business_unit on each call") {
		t.Fatalf("whoami = %q", text)
	}
}

func TestIntegrationSetReadsTheSettingsTheWayThePlatformGivesThem(t *testing.T) {
	for name, properties := range map[string]string{
		"an object": `{"mode":"inline","replicas":2}`,
		"a string":  `"{\"mode\":\"inline\",\"replicas\":2}"`,
	} {
		api := &fakeAPI{answers: map[string]string{
			"GET /platform/v1/integrations/envs/nabc/states":     integrationStates,
			"GET /platform/v1/integrations/a1/components/orders": `{"componentType":"integration","properties":` + properties + `}`,
		}}
		agent := agentOf(t, depsWith(inProd(), api))
		text, failed := callText(t, agent, "resource_set", map[string]any{
			"kind": "integration", "name": "orders",
			"routes": []any{map[string]any{"name": "orders.yaml", "content": "- from:\n    uri: timer:tick\n"}},
		})
		if failed {
			t.Fatalf("%s: %s", name, text)
		}
		put := api.last("PUT")
		var sent map[string]any
		if err := json.Unmarshal([]byte(put.body["properties"].(string)), &sent); err != nil {
			t.Fatalf("%s: properties = %v", name, put.body["properties"])
		}
		sources, _ := sent["sources"].([]any)
		if put.path != "/platform/v1/integrations/a1/components/orders" || sent["replicas"] != float64(2) || len(sources) != 1 {
			t.Fatalf("%s: sent %+v to %s", name, sent, put.path)
		}
	}
}

func TestComponentPropertiesOfNothing(t *testing.T) {
	for _, raw := range []string{``, `null`, `""`} {
		got, err := componentProperties(json.RawMessage(raw))
		if err != nil || len(got) != 0 {
			t.Fatalf("%q: %v, %v", raw, got, err)
		}
	}
	if _, err := componentProperties(json.RawMessage(`[1]`)); err == nil {
		t.Fatal("a list is not settings")
	}
}
