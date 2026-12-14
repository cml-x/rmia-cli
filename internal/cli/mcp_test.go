package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

// agentOf connects a client to the MCP server of rmia, as an agent's application does.
func agentOf(t *testing.T, d Deps) *mcp.ClientSession {
	t.Helper()
	server, err := mcpserver.New("test", commandsFor(d), mcpTools)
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

func textOf(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("content = %+v", result.Content)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content = %+v", result.Content[0])
	}
	return text.Text
}

func TestMCPServesEachToolWithTheHelpAndTheHintsOfItsCommand(t *testing.T) {
	listed, err := agentOf(t, Deps{}).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != len(mcpTools) {
		t.Fatalf("%d tools for %d entries", len(listed.Tools), len(mcpTools))
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		tools[tool.Name] = tool
	}

	status := tools["service_status"]
	if status == nil || !status.Annotations.ReadOnlyHint || !strings.Contains(status.Description, "Needs:") {
		t.Fatalf("service_status = %+v", status)
	}
	schema := status.InputSchema.(map[string]any)
	properties := schema["properties"].(map[string]any)
	for _, name := range []string{"service", "env", "business_unit"} {
		if _, ok := properties[name]; !ok {
			t.Errorf("service_status has no %s: %v", name, properties)
		}
	}
	if _, ok := properties["output"]; ok {
		t.Error("the output format is not for the agent to choose")
	}
	if required := schema["required"].([]any); len(required) != 1 || required[0] != "service" {
		t.Errorf("required = %v", required)
	}

	enable := tools["capacity_enable"].InputSchema.(map[string]any)["properties"].(map[string]any)
	if _, ok := enable["settings"]; !ok || enable["file"] != nil || enable["set"] != nil {
		t.Errorf("capacity_enable takes its settings as an object: %v", enable)
	}
	if hint := tools["service_apply"].Annotations.DestructiveHint; hint == nil || *hint {
		t.Error("service_apply writes without taking anything down")
	}
	if hint := tools["service_recycle"].Annotations.DestructiveHint; hint == nil || !*hint {
		t.Error("service_recycle takes a service down")
	}
}

func TestMCPToolAnswersWhatThePlatformAnswered(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments/nabc/policies/web/status": `{"name":"web","state":"ready","label":"Ready","signal":"green"}`,
	}}
	agent := agentOf(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api))
	result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "policy_status", Arguments: map[string]any{"name": "web"},
	})
	if err != nil || result.IsError {
		t.Fatalf("%v, %+v", err, result)
	}
	var read map[string]any
	if err := json.Unmarshal([]byte(textOf(t, result)), &read); err != nil || read["signal"] != "green" {
		t.Fatalf("answer = %s, %v", textOf(t, result), err)
	}
}

func TestMCPToolSendsTheSettingsGivenAsAnObject(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"PUT /cloud/v1/environments/nabc/capacities/link/erp/pl-destinations": `{"created":true}`,
	}}
	agent := agentOf(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api))
	result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "capacity_enable",
		Arguments: map[string]any{
			"part": "link/erp", "capacity": "pl-destinations",
			"settings": map[string]any{"destinations": []any{map[string]any{"host": "erp.internal"}}},
		},
	})
	if err != nil || result.IsError {
		t.Fatalf("%v, %s", err, textOf(t, result))
	}
	sent, _ := api.last("PUT").body["properties"].(map[string]any)
	if destinations, _ := sent["destinations"].([]any); len(destinations) != 1 {
		t.Fatalf("body = %+v", api.last("PUT").body)
	}
}

func TestMCPToolReportsAnErrorToTheAgent(t *testing.T) {
	agent := agentOf(t, depsWith(inBusinessUnit(nil), &fakeAPI{}))
	for name, arguments := range map[string]map[string]any{
		"no environment":   {"service": "logging"},
		"an option as arg": {"service": "--help", "env": "nabc"},
		"an unknown input": {"service": "logging", "env": "nabc", "force": true},
	} {
		result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "service_status", Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !result.IsError || strings.TrimSpace(textOf(t, result)) == "" {
			t.Errorf("%s: answered %q without an error", name, textOf(t, result))
		}
	}
}
