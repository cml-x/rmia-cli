package hosted

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTheQuotaIsPerUserAndPerMinute(t *testing.T) {
	now := time.Date(2026, 12, 23, 20, 0, 40, 0, time.UTC)
	q := newQuota(2)
	q.now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if _, ok := q.take("ada"); !ok {
			t.Fatalf("reading %d is refused", i+1)
		}
	}
	if wait, ok := q.take("ada"); ok || wait != 20*time.Second {
		t.Fatalf("the third: %v, wait %s", ok, wait)
	}
	if _, ok := q.take("grace"); !ok {
		t.Fatal("another user is refused")
	}
	now = now.Add(20 * time.Second)
	if _, ok := q.take("ada"); !ok {
		t.Fatal("the next minute is refused")
	}
}

func TestReadingsOfObserveAreLimitedAndReportedWithTheirScope(t *testing.T) {
	_, written := recording(t)
	p := newPlatform(t)
	// One handler for all the calls, as in service: hostedWith makes one for each.
	var handler http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(server.Close)
	var err error
	handler, err = NewHandler(context.Background(), Config{PublicURL: server.URL, PlatformURL: p.URL, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := agentAt(t, server.URL+Path, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	read := func() string {
		answer, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "logs_read", Arguments: map[string]any{
			"kind": "integration", "name": "orders", "business_unit": "bu-1", "env": "nowhere", "since": "2h", "contains": "customer-42",
		}})
		if err != nil || !answer.IsError {
			t.Fatalf("%v, %+v", err, answer)
		}
		return answer.Content[0].(*mcp.TextContent).Text
	}
	// The minute may turn once while the calls go.
	refused := ""
	for i := 0; i <= 2*observingPerMinute && refused == ""; i++ {
		if text := read(); strings.Contains(text, "a minute at most") {
			refused = text
		}
	}
	if refused == "" {
		t.Error("no reading was refused")
	}
	finder, err := agentAt(t, server.URL+Path+"?discovery=true", goodToken)
	if err != nil {
		t.Fatal(err)
	}
	limited := false
	for i := 0; i <= 2*observingPerMinute && !limited; i++ {
		answer, err := finder.CallTool(context.Background(), &mcp.CallToolParams{Name: "tool_call", Arguments: map[string]any{
			"name": "logs_errors", "arguments": map[string]any{"kind": "integration", "name": "orders", "business_unit": "bu-1", "env": "nowhere"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		limited = strings.Contains(answer.Content[0].(*mcp.TextContent).Text, "a minute at most")
	}
	if !limited {
		t.Error("a reading made with tool_call is not counted")
	}
	if listed, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "env_list", Arguments: map[string]any{"business_unit": "bu-1"}}); err != nil || listed.IsError {
		t.Errorf("a tool that reads nothing of RMIA Observe is limited too: %v, %+v", err, listed)
	}
	all := strings.Join(written.written(), "\n")
	for _, want := range []string{"tools/call logs_read error", "tools/call logs_errors error", "user.id=user-1", "rmia.business_unit.id=bu-1", "rmia.environment=nowhere", "rmia.period.since=2h"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %s in the log", want)
		}
	}
	if strings.Contains(all, "customer-42") || strings.Contains(all, "orders") {
		t.Error("the log carries what was searched")
	}
}
