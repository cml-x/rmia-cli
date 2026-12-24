package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestADeletionWithYesFalseIsRefusedBeforeThePlatformIsCalled(t *testing.T) {
	for _, command := range [][]string{
		{"integration", "delete", "orders", "--yes=false"},
		{"stream", "topic", "delete", "orders", "--yes=false"},
		{"secret", "delete", "orders-db", "--yes=false"},
		{"env", "delete", "production", "--yes=false"},
		{"target", "delete", "paris-dev", "--yes=false"},
		{"service", "delete", "logging", "--yes=false"},
		{"link", "delete", "erp", "--yes=false"},
		{"policy", "delete", "web", "--yes=false"},
		{"log", "destination", "delete", "loki-1", "--yes=false"},
		{"log", "flow", "delete", "flow-1", "--yes=false"},
		{"capacity", "disable", "link/erp", "pl-destinations", "--yes=false"},
	} {
		api := &fakeAPI{answers: map[string]string{}}
		_, err := runWith(t, depsWith(inBusinessUnit(nil), api), command...)
		if err == nil || !strings.Contains(err.Error(), "not confirmed") {
			t.Errorf("%v: err = %v", command, err)
		}
		if len(api.calls) != 0 {
			t.Errorf("%v: the platform is called: %+v", command, api.calls)
		}
	}
}

func TestMCPRefusesADeletionTheUserDidNotConfirm(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{}}
	agent := agentOf(t, depsWith(inBusinessUnit(nil), api))
	for name, args := range map[string]map[string]any{
		"resource_delete": {"kind": "integration", "name": "orders", "yes": false},
		"secret_delete":   {"name": "orders-db", "yes": false},
	} {
		result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if !result.IsError || !strings.Contains(textOf(t, result), "not confirmed") {
			t.Errorf("%s: result = %s", name, textOf(t, result))
		}
	}
	if len(api.calls) != 0 {
		t.Errorf("the platform is called: %+v", api.calls)
	}
}

func TestMCPResourceStatusDoesNotOfferVerbose(t *testing.T) {
	listed, err := agentOf(t, Deps{}).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name != "resource_status" {
			continue
		}
		schema, _ := tool.InputSchema.(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		if _, offered := properties["verbose"]; offered {
			t.Errorf("resource_status offers verbose, which changes nothing in JSON")
		}
		return
	}
	t.Fatal("resource_status is not served")
}

func TestEnvironmentsThePlatformMadeAreNotChosen(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": `{"envs":[
		{"name":"nabc","alias":"production"},
		{"name":"syc-n7hm","alias":"syc-n7hm","description":"Automatically converted from KubeVela Application in Kubernetes."},
		{"name":"sync-bu1","alias":"sync-bu1"},
		{"name":"cloud-1","type":"cloud"}]}`}}
	envs, err := listEnvironments(context.Background(), target{api: api, businessUnit: "bu1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 1 || envs[0].Name != "nabc" {
		t.Errorf("envs = %+v", envs)
	}
}

func TestARouteWithoutFileIsNamedAfterItsEndpoint(t *testing.T) {
	for from, want := range map[string]string{
		"timer:tick?period=10000":       "timer-tick",
		"kafka:orders?brokers=bus:9092": "kafka-orders",
		"platform-http:/api/orders":     "platform-http-api-orders",
		"?":                             "route",
	} {
		if got := routeIDOf(from); got != want {
			t.Errorf("routeIDOf(%q) = %q, want %q", from, got, want)
		}
	}
	out, err := runWith(t, Deps{}, "route", "init", "--print")
	if err != nil {
		t.Fatal(err)
	}
	if r := readRoute(t, out)[0].Route; r.ID != "timer-tick" {
		t.Errorf("route = %+v", r)
	}
}

func TestEveryMCPToolThatDeletesAsksForAConfirmation(t *testing.T) {
	listed, err := agentOf(t, Deps{}).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if !strings.HasSuffix(tool.Name, "_delete") && !strings.HasSuffix(tool.Name, "_recycle") && tool.Name != "capacity_disable" {
			continue
		}
		schema, _ := tool.InputSchema.(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		if _, asked := properties["yes"]; !asked {
			t.Errorf("%s does not take yes", tool.Name)
		}
	}
}
