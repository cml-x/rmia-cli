package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"sigs.k8s.io/yaml"
)

type yamlRoute []struct {
	Route struct {
		ID   string `json:"id"`
		From struct {
			URI   string           `json:"uri"`
			Steps []map[string]any `json:"steps"`
		} `json:"from"`
	} `json:"route"`
}

func readRoute(t *testing.T, text string) yamlRoute {
	t.Helper()
	var r yamlRoute
	if err := yaml.Unmarshal([]byte(text), &r); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, text)
	}
	if len(r) != 1 {
		t.Fatalf("routes = %d\n%s", len(r), text)
	}
	return r
}

func TestRouteInitWritesARouteFromATimerThatLogs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hello.yaml")
	if _, err := runWith(t, Deps{}, "route", "init", file); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	r := readRoute(t, string(text))[0].Route
	if r.ID != "hello" || r.From.URI != routeFrom || len(r.From.Steps) != 2 {
		t.Fatalf("route = %+v", r)
	}
	if r.From.Steps[1]["log"].(map[string]any)["message"] != "${body}" {
		t.Fatalf("steps = %+v", r.From.Steps)
	}
	if _, err := runWith(t, Deps{}, "route", "init", file); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("err = %v", err)
	}
}

func TestRouteInitFromAnotherEndpointOnlyLogs(t *testing.T) {
	out, err := runWith(t, Deps{}, "route", "init", "--print", "--from", "kafka:orders?brokers=bus:9092", "--id", "orders-in")
	if err != nil {
		t.Fatal(err)
	}
	r := readRoute(t, out)[0].Route
	if r.ID != "orders-in" || r.From.URI != "kafka:orders?brokers=bus:9092" || len(r.From.Steps) != 1 {
		t.Fatalf("route = %+v", r)
	}
}

func TestMCPRouteInitGivesTheRouteWithoutWritingIt(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	result, err := agentOf(t, Deps{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "route_init", Arguments: map[string]any{"file": "hello.yaml"},
	})
	if err != nil || result.IsError {
		t.Fatalf("err = %v, result = %+v", err, result)
	}
	if r := readRoute(t, textOf(t, result))[0].Route; r.ID != "hello" {
		t.Fatalf("route = %+v", r)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("files written: %v", entries)
	}
}
