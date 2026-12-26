package cli

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

func discovering(t *testing.T, api *fakeAPI, asked mcpserver.Selection) *mcp.ClientSession {
	t.Helper()
	asked.Discovery = true
	server, err := NewMCPServer(depsWith(inProd(), api), asked)
	if err != nil {
		t.Fatal(err)
	}
	return connected(t, server)
}

type searched struct {
	Tools []struct {
		Name        string
		ReadOnly    bool
		InputSchema map[string]any
	}
	Others []string
}

func search(t *testing.T, session *mcp.ClientSession, args map[string]any) (found searched, names []string) {
	t.Helper()
	text, failed := callText(t, session, "tool_search", args)
	if failed {
		t.Fatalf("%v: %s", args, text)
	}
	if len(text) > 60<<10 {
		t.Errorf("%v: %d bytes", args, len(text))
	}
	if err := json.Unmarshal([]byte(text), &found); err != nil {
		t.Fatal(err)
	}
	for _, tool := range found.Tools {
		names = append(names, tool.Name)
	}
	return found, names
}

func TestDiscoveryAnnouncesTheTwoToolsAndThosePinned(t *testing.T) {
	everywhere := []string{"bu_list", "env_list", "tool_call", "tool_search", "whoami"}
	for _, tc := range []struct {
		asked mcpserver.Selection
		also  []string
	}{
		{mcpserver.Selection{}, []string{"env_status", "health_check", "resource_list", "resource_status"}},
		{mcpserver.Selection{Toolsets: []mcpserver.Toolset{mcpserver.Projects}}, nil},
	} {
		tc.asked.Discovery = true
		server, err := NewMCPServer(Deps{}, tc.asked)
		got := slices.Sorted(maps.Keys(toolsOf(t, server, err)))
		if want := slices.Sorted(slices.Values(append(tc.also, everywhere...))); !slices.Equal(got, want) {
			t.Errorf("%v, want %v", got, want)
		}
	}
	server, err := NewMCPServer(Deps{}, mcpserver.Selection{Discovery: true, ReadOnly: true})
	if tools := toolsOf(t, server, err); !tools["tool_call"].Annotations.ReadOnlyHint {
		t.Error("tool_call does not say that it only reads")
	}
	server, err = NewMCPServer(Deps{}, mcpserver.Selection{Discovery: true})
	if hint := toolsOf(t, server, err)["tool_call"].Annotations.DestructiveHint; hint == nil || !*hint {
		t.Error("tool_call does not say that it may take something down")
	}
}

func TestToolSearchFindsTheToolOfATask(t *testing.T) {
	session := discovering(t, &fakeAPI{}, mcpserver.Selection{})
	for query, want := range map[string]string{
		"project_validate":                       "project_validate",
		"restart an integration":                 "resource_recycle",
		"deploy an integration":                  "resource_apply",
		"create a kafka topic":                   "resource_create",
		"read the logs of an integration":        "logs_read",
		"why does my integration fail":           "health_check",
		"publish a release of a project":         "project_release",
		"change the number of instances":         "resource_scale",
		"go back to the previous revision":       "resource_rollback",
		"compare two versions of a project":      "project_diff",
		"write files in a project":               "project_write",
		"generate routes from an OpenAPI schema": "route_from_schema",
		"create a private link":                  "link_create",
		"activate event streams":                 "service_activate",
		"make a secret available":                "secret_distribute",
		"cpu and memory of the environment":      "env_usage",
		"read the wiki of a project":             "project_wiki_read",
		"build logs":                             "build_logs",
		"network policy rules":                   "policy_rules",
		"send logs to a destination":             "log_destination_create",
		"search the Camel components":            "project_catalog_list",
	} {
		if _, names := search(t, session, map[string]any{"query": query}); !slices.Contains(names, want) {
			t.Errorf("%q gives %v, without %s", query, names, want)
		}
	}
	found, names := search(t, session, map[string]any{"query": "resource_scale", "limit": 1})
	if len(names) != 1 || names[0] != "resource_scale" || found.Tools[0].InputSchema["properties"] == nil || len(found.Others) == 0 {
		t.Errorf("%+v", found)
	}
	if found, names := search(t, session, map[string]any{"query": "zzz"}); len(names) != 0 || len(found.Others) != len(mcpTools)+len(mcpFamilies()) {
		t.Errorf("nothing found gives %v and %d names", names, len(found.Others))
	}
	search(t, session, map[string]any{"query": "resource integration environment", "limit": 20})
	for _, args := range []map[string]any{{}, {"query": "a", "limit": 21}, {"query": "a", "toolset": "common"}, {"query": "a", "page": 2}} {
		if text, failed := callText(t, session, "tool_search", args); !failed {
			t.Errorf("%v answered %s", args, text)
		}
	}
}

func TestDiscoveryKeepsToTheSelection(t *testing.T) {
	kinds, sets := map[string]mcpserver.Kind{}, map[string]mcpserver.Toolset{}
	for _, e := range mcpTools {
		kinds[e.Name()], sets[e.Name()] = e.Kind, e.Toolset
	}
	for _, f := range mcpFamilies() {
		kinds[f.Name], sets[f.Name] = f.Kind, f.Toolset
	}
	api := &fakeAPI{}
	session := discovering(t, api, mcpserver.Selection{Toolsets: []mcpserver.Toolset{mcpserver.Operations}, ReadOnly: true})
	for _, query := range []string{"delete", "create", "project", "cluster environment", "resource", "zzz"} {
		found, names := search(t, session, map[string]any{"query": query, "limit": 20})
		for _, name := range append(names, found.Others...) {
			if kinds[name] != mcpserver.Read || (sets[name] != mcpserver.Operations && sets[name] != mcpserver.Common) {
				t.Errorf("%q gives %s", query, name)
			}
		}
	}
	for name, want := range map[string]string{"resource_apply": "only reads", "project_list": "group projects", "nope": "tool_search", "tool_call": "directly", "": "name is needed"} {
		text, failed := callText(t, session, "tool_call", map[string]any{"name": name, "arguments": map[string]any{}})
		if !failed || !strings.Contains(text, want) {
			t.Errorf("%q answered %q", name, text)
		}
	}
	if text, failed := callText(t, session, "tool_search", map[string]any{"query": "project", "toolset": "projects"}); !failed || !strings.Contains(text, "only the groups operations") {
		t.Errorf("%q", text)
	}
	if len(api.calls) != 0 {
		t.Errorf("%+v", api.calls)
	}
}

func TestToolCallAnswersAsADirectCall(t *testing.T) {
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"project_files", map[string]any{"project": "orders"}},
		{"project_files", map[string]any{"project": "orders", "nope": 1}},
		{"project_files", nil},
		{"project_delete", map[string]any{"project": "orders"}},
		{"resource_status", map[string]any{"kind": "nope", "name": "orders"}},
	} {
		one, other := ordersAPI(nil), ordersAPI(nil)
		server, err := NewMCPServer(depsWith(inProd(), one), mcpserver.Selection{})
		if err != nil {
			t.Fatal(err)
		}
		want, wantFailed := callText(t, connected(t, server), tc.name, tc.args)
		wrapped := map[string]any{"name": tc.name}
		if tc.args != nil {
			wrapped["arguments"] = tc.args
		}
		got, failed := callText(t, discovering(t, other, mcpserver.Selection{}), "tool_call", wrapped)
		if got != want || failed != wantFailed || len(one.calls) != len(other.calls) {
			t.Errorf("%s: %v %q, directly %v %q", tc.name, failed, got, wantFailed, want)
		}
	}
	session := discovering(t, &fakeAPI{}, mcpserver.Selection{})
	if text, failed := callText(t, session, "tool_call", map[string]any{"name": "whoami", "arguments": "{}"}); !failed || !strings.Contains(text, "JSON object") {
		t.Errorf("%q", text)
	}
}

func TestWithoutDiscoveryTheTwoToolsDoNotExist(t *testing.T) {
	server, err := NewMCPServer(Deps{}, mcpserver.Selection{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connected(t, server).CallTool(context.Background(), &mcp.CallToolParams{Name: "tool_call", Arguments: map[string]any{"name": "whoami"}}); err == nil {
		t.Error("tool_call runs")
	}
}
