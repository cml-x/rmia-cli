package hosted

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type lines struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (l *lines) Export(_ context.Context, records []sdklog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range records {
		l.records = append(l.records, r.Clone())
	}
	return nil
}
func (l *lines) Shutdown(context.Context) error   { return nil }
func (l *lines) ForceFlush(context.Context) error { return nil }

func (l *lines) written() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var all []string
	for _, r := range l.records {
		text := r.SeverityText() + " " + r.Body().AsString()
		r.WalkAttributes(func(kv attribute.KeyValue) bool {
			text += " " + string(kv.Key) + "=" + kv.Value.Emit()
			return true
		})
		all = append(all, text+" trace="+r.TraceID().String())
	}
	return all
}

// recording installs providers that keep what the server reports, as its program does with
// the ones that export it.
func recording(t *testing.T) (*tracetest.SpanRecorder, *lines) {
	t.Helper()
	spans, written := tracetest.NewSpanRecorder(), &lines{}
	traces := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	logs := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(written)))
	formerTraces, formerLogs, formerCarrier := otel.GetTracerProvider(), otel.GetLoggerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(traces)
	otel.SetLoggerProvider(logs)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(formerTraces)
		otel.SetLoggerProvider(formerLogs)
		otel.SetTextMapPropagator(formerCarrier)
	})
	return spans, written
}

type carried struct {
	mu     sync.Mutex
	traces []string
}

func (c *carried) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/cloud/v1/environments") {
		c.mu.Lock()
		c.traces = append(c.traces, r.Header.Get("traceparent"))
		c.mu.Unlock()
	}
	return http.DefaultTransport.RoundTrip(r)
}

func named(spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	for _, s := range spans {
		if s.Name() == name {
			return s
		}
	}
	return nil
}

func TestAToolCalledIsOneTraceFromTheRequestToThePlatform(t *testing.T) {
	spans, written := recording(t)
	p := newPlatform(t)
	out := &carried{}
	agent, err := agentAt(t, hostedWith(t, p, Config{HTTP: &http.Client{Transport: out}}).URL+Path, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "env_list", Arguments: map[string]any{"business_unit": "bu-1"}})
	if err != nil || listed.IsError {
		t.Fatalf("%v, %+v", err, listed)
	}
	refused, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "env_list", Arguments: map[string]any{}})
	if err != nil || !refused.IsError {
		t.Fatalf("%v, %+v", err, refused)
	}
	_ = agent.Close()

	ended := spans.Ended()
	tool := named(ended, "tools/call env_list")
	if tool == nil {
		t.Fatalf("no span for the tool among %d", len(ended))
	}
	var request sdktrace.ReadOnlySpan
	for _, s := range ended {
		if s.Name() == "POST "+Path && s.SpanContext().SpanID() == tool.Parent().SpanID() {
			request = s
		}
	}
	if request == nil {
		t.Fatal("the span of the tool is not under the span of its request")
	}
	out.mu.Lock()
	sent := append([]string(nil), out.traces...)
	out.mu.Unlock()
	if len(sent) != 1 || !strings.Contains(sent[0], tool.SpanContext().TraceID().String()) {
		t.Errorf("the platform was called with %q, the trace is %s", sent, tool.SpanContext().TraceID())
	}
	has := map[string]string{}
	for _, kv := range tool.Attributes() {
		has[string(kv.Key)] = kv.Value.Emit()
	}
	if has["gen_ai.tool.name"] != "env_list" || has["user.id"] != "user-1" || has["rmia.organization.id"] != "org-1" || has["rmia.outcome"] != outcomeOK {
		t.Errorf("the span of the tool says %v", has)
	}
	failed := 0
	for _, s := range ended {
		if s.Name() == "tools/call env_list" && s.Status().Code == codes.Error {
			failed++
		}
	}
	if failed != 1 {
		t.Errorf("%d spans of the tool ended in error, one call did", failed)
	}

	for _, s := range ended {
		for _, kv := range s.Attributes() {
			if value := kv.Value.Emit(); strings.Contains(value, goodToken) || strings.Contains(value, "bu-1") && s.SpanKind().String() != "client" {
				t.Errorf("the span %s carries %s=%s", s.Name(), kv.Key, value)
			}
		}
	}
	all := strings.Join(written.written(), "\n")
	if !strings.Contains(all, "INFO tools/call env_list ok") || !strings.Contains(all, "WARN tools/call env_list error") {
		t.Errorf("the tools are not in the log:\n%s", all)
	}
	if !strings.Contains(all, "INFO POST "+Path+" OK") || !strings.Contains(all, "trace="+tool.SpanContext().TraceID().String()) {
		t.Errorf("the requests are not in the log with their trace:\n%s", all)
	}
	if strings.Contains(all, goodToken) || strings.Contains(all, "bu-1") {
		t.Errorf("the log carries what a tool was given:\n%s", all)
	}
}

func TestTheQueryOfAnAddressAndTheChecksStayOutOfTheTelemetry(t *testing.T) {
	spans, written := recording(t)
	p := newPlatform(t)
	server := brokered(t, p)
	for _, address := range []string{healthPath, iconPath, callbackPath + "?code=the-code&state=the-state", "/nowhere/the-path"} {
		resp, err := http.Get(server.URL + address)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	ended := spans.Ended()
	if named(ended, "GET "+callbackPath) == nil || named(ended, "GET "+unmatched) == nil {
		t.Errorf("the requests are not named after their routes")
	}
	seen := fmt.Sprint(written.written())
	for _, s := range ended {
		seen += " " + s.Name()
		for _, kv := range s.Attributes() {
			seen += " " + string(kv.Key) + "=" + kv.Value.Emit()
		}
	}
	for _, kept := range []string{"the-code", "the-state", "healthz", "icon.svg"} {
		if strings.Contains(seen, kept) {
			t.Errorf("%q is reported: %s", kept, seen)
		}
	}
}
