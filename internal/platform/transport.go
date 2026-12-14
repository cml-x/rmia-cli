package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"runtime"
)

// Tagged makes every request of rmia known to the services it calls: a User-Agent that names
// the CLI, its version and the system, and a W3C traceparent, so that the calls of one command
// are one trace in the telemetry of the platform. The CLI exports no telemetry of its own.
func Tagged(next http.RoundTripper, version string) http.RoundTripper {
	return tagged{next: next, agent: "rmia/" + version + " (" + runtime.GOOS + "/" + runtime.GOARCH + ")", trace: newTraceID()}
}

type tagged struct {
	next  http.RoundTripper
	agent string
	trace string
}

func (t tagged) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", t.agent)
	}
	if req.Header.Get("traceparent") == "" {
		trace := t.trace
		if own, ok := req.Context().Value(traceKey{}).(string); ok {
			trace = own
		}
		// Each call is a span of its own under the trace; 01 asks the services to record it.
		req.Header.Set("traceparent", "00-"+trace+"-"+randomHex(8)+"-01")
	}
	return t.next.RoundTrip(req)
}

type traceKey struct{}

// WithTrace starts a trace of its own for the calls made with ctx, for a process that serves
// several requests, such as rmia mcp with one trace per tool call. Without it, the calls of
// the process share one trace.
func WithTrace(ctx context.Context) context.Context {
	return context.WithValue(ctx, traceKey{}, newTraceID())
}

func newTraceID() string { return randomHex(16) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
