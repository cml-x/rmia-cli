package cli

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

// agentOf connects a client to the MCP server of rmia, as an agent's application does.
func agentOf(t *testing.T, d Deps) *mcp.ClientSession {
	t.Helper()
	server, err := NewMCPServer(d, mcpserver.All)
	if err != nil {
		t.Fatal(err)
	}
	return connected(t, server)
}

func connected(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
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
	if want := len(mcpTools) + len(mcpFamilies()); len(listed.Tools) != want {
		t.Fatalf("%d tools for %d entries", len(listed.Tools), want)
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

func TestMCPFamilyRunsTheCommandOfTheKindGiven(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/environments":            envList,
		"POST /platform/v1/integrations/create": `{"environment":"nabc","application":"a9","component":"orders"}`,
	}}
	agent := agentOf(t, depsWith(inProd(), api))
	result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "resource_create",
		Arguments: map[string]any{
			"kind": "integration", "name": "orders",
			"routes": []any{map[string]any{"name": "orders.yaml", "content": "- from:\n    uri: timer:tick\n"}},
		},
	})
	if err != nil || result.IsError {
		t.Fatalf("%v, %s", err, textOf(t, result))
	}
	var create apiCall
	for _, call := range api.calls {
		if call.path == "/platform/v1/integrations/create" {
			create = call
		}
	}
	properties, _ := create.body["properties"].(map[string]any)
	sources, _ := properties["sources"].([]any)
	if len(sources) != 1 || sources[0].(map[string]any)["name"] != "orders.yaml" || !strings.Contains(sources[0].(map[string]any)["content"].(string), "timer:tick") {
		t.Fatalf("body = %+v", create.body)
	}
}

func TestMCPFamilyRefusesWhatItsKindDoesNotTake(t *testing.T) {
	agent := agentOf(t, depsWith(inProd(), &fakeAPI{}))
	for name, arguments := range map[string]map[string]any{
		"no kind":                    {"name": "orders"},
		"an unknown kind":            {"kind": "queue", "name": "orders"},
		"an option of another kind":  {"kind": "api-gateway", "name": "edge", "cluster": "bus"},
		"a file with a folder in it": {"kind": "integration", "name": "orders", "routes": []any{map[string]any{"name": "../orders.yaml", "content": "x"}}},
	} {
		result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "resource_create", Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !result.IsError {
			t.Errorf("%s: answered %q without an error", name, textOf(t, result))
		}
	}
}

func TestMCPKeepsTheValuesOfConfigurationsOutOfReach(t *testing.T) {
	listed, err := agentOf(t, Deps{}).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		switch tool.Name {
		case "secret_reveal", "secret_create", "secret_set", "login", "set_bu", "set_env":
			t.Errorf("%s is served", tool.Name)
		}
		for _, prefix := range []string{"remote_use", "install", "create_", "add_", "private_link", "project_init", "project_fetch", "project_push"} {
			if strings.HasPrefix(tool.Name, prefix) {
				t.Errorf("%s is served, and does not act through the API of the platform alone", tool.Name)
			}
		}
		if strings.Contains(tool.Name, "delete") || strings.Contains(tool.Name, "recycle") {
			if hint := tool.Annotations.DestructiveHint; hint == nil || !*hint {
				t.Errorf("%s is not marked as destructive", tool.Name)
			}
		}
	}
}

func TestMCPCreatesAnEnvironmentWithoutTouchingTheContext(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"GET /cloud/v1/targets":       `{"targets":[{"name":"ntgt","alias":"paris-prod","cluster":{"clusterName":"paris-1"}}]}`,
		"POST /cloud/v1/environments": `{"name":"env-9","alias":"production"}`,
	}}
	agent := agentOf(t, depsWith(inBusinessUnit(nil), api))

	listed, err := agent.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name != "env_create" {
			continue
		}
		properties := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		if _, ok := properties["use"]; ok {
			t.Error("env_create offers to change the environment of the machine")
		}
		if _, ok := properties["alias"]; !ok {
			t.Errorf("env_create has no alias: %v", properties)
		}
	}

	result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "env_create", Arguments: map[string]any{"alias": "Production", "target": "paris-prod", "type": "production"}})
	if err != nil || result.IsError {
		t.Fatalf("%v, %+v", err, result)
	}
	if body := api.last("POST").body; !strings.Contains(textOf(t, result), "env-9") || body["alias"] != "production" || body["type"] != "production" {
		t.Errorf("answered %q, sent %+v", textOf(t, result), body)
	}
}

func TestMCPCreatesAProjectWithoutWritingItsFiles(t *testing.T) {
	folder := t.TempDir()
	t.Chdir(folder)
	api := &fakeAPI{answers: map[string]string{
		"POST /assets/v1/repositories/bu-1": `{"data":{"name":"orders"}}`,
	}}
	agent := agentOf(t, depsWith(inBusinessUnit(nil), api))

	listed, err := agent.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name != "project_create" {
			continue
		}
		properties := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		if properties["dir"] != nil || properties["no_fetch"] != nil || properties["template"] == nil {
			t.Errorf("project_create takes %v", properties)
		}
		if strings.Contains(tool.Description, "--dir") || !strings.Contains(tool.Description, "written nowhere else") {
			t.Errorf("project_create is described as the command: %s", tool.Description)
		}
	}

	result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "project_create", Arguments: map[string]any{"name": "orders"}})
	if err != nil || result.IsError {
		t.Fatalf("%v, %+v", err, result)
	}
	if entries, _ := os.ReadDir(folder); len(entries) > 0 {
		t.Errorf("files were written on the machine: %v", entries)
	}
	for _, call := range api.calls {
		if strings.Contains(call.path, "archive") || strings.Contains(call.path, "contents") {
			t.Errorf("the files of the project were read: %s", call.path)
		}
	}
}

func toolsOf(t *testing.T, server *mcp.Server, err error) map[string]*mcp.Tool {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	listed, err := connected(t, server).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		tools[tool.Name] = tool
	}
	return tools
}

func TestMCPNeverServesAnAccessToAServer(t *testing.T) {
	for _, served := range append(mcpserver.Servers(), mcpserver.All) {
		local, err := NewMCPServer(Deps{}, served)
		for name := range toolsOf(t, local, err) {
			if strings.HasPrefix(name, "remote") || name == "cluster_create" {
				t.Errorf("%s serves %s", served.Name(), name)
			}
		}
	}
}

func TestMCPDividesTheToolsBetweenTheServers(t *testing.T) {
	local, err := NewMCPServer(Deps{}, mcpserver.All)
	all := toolsOf(t, local, err)
	common := []string{"whoami", "bu_list", "env_list"}
	holders := map[string]int{}
	for _, served := range mcpserver.Servers() {
		local, err := NewMCPServer(Deps{}, served)
		onMachine := toolsOf(t, local, err)
		shared, err := NewSharedMCPServer("test", served, func(context.Context, *mcp.CallToolRequest) (Deps, error) { return Deps{}, nil })
		hosted := toolsOf(t, shared, err)
		if len(onMachine) != len(hosted) {
			t.Errorf("%s: %d tools on the machine, %d hosted", served.Name(), len(onMachine), len(hosted))
		}
		for name := range onMachine {
			if hosted[name] == nil {
				t.Errorf("%s: %s is not hosted", served.Name(), name)
			}
			holders[name]++
		}
		for _, name := range common {
			if onMachine[name] == nil {
				t.Errorf("%s has no %s", served.Name(), name)
			}
		}
	}
	for name := range all {
		want := 1
		if slices.Contains(common, name) {
			want = len(mcpserver.Servers())
		}
		if holders[name] != want {
			t.Errorf("%s is on %d servers, not %d", name, holders[name], want)
		}
	}
	if len(holders) != len(all) {
		t.Errorf("%d tools on the servers, %d in all", len(holders), len(all))
	}
}

func TestMCPNamesTheToolsOfTheOtherServers(t *testing.T) {
	local, err := NewMCPServer(Deps{}, mcpserver.Infra)
	bind := toolsOf(t, local, err)["group_bind"]
	if bind == nil || !strings.Contains(bind.Description, "resource_apply") {
		t.Fatalf("group_bind = %+v", bind)
	}
}
