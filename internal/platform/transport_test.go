package platform

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

var traceparent = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-01$`)

func TestTheCallsNameRmiaAndShareOneTrace(t *testing.T) {
	var agents, parents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents = append(agents, r.UserAgent())
		parents = append(parents, r.Header.Get("traceparent"))
	}))
	defer srv.Close()
	client := &http.Client{Transport: Tagged(http.DefaultTransport, "0.3.4")}
	for range 2 {
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	resp, err := client.Do(mustRequest(t, WithTrace(context.Background()), srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if !strings.HasPrefix(agents[0], "rmia/0.3.4 (") {
		t.Errorf("User-Agent = %q", agents[0])
	}
	var traces, spans []string
	for _, p := range parents {
		m := traceparent.FindStringSubmatch(p)
		if m == nil {
			t.Fatalf("traceparent = %q", p)
		}
		traces, spans = append(traces, m[1]), append(spans, m[2])
	}
	if traces[0] != traces[1] {
		t.Error("the calls of one process are in different traces")
	}
	if spans[0] == spans[1] {
		t.Error("two calls share a span")
	}
	if traces[2] == traces[0] {
		t.Error("WithTrace did not start a trace of its own")
	}
}

func TestATraceGivenByTheCallerIsKept(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Get("traceparent") }))
	defer srv.Close()
	req := mustRequest(t, context.Background(), srv.URL)
	const given = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	req.Header.Set("traceparent", given)
	resp, err := (&http.Client{Transport: Tagged(http.DefaultTransport, "dev")}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got != given {
		t.Errorf("traceparent = %q", got)
	}
}

func mustRequest(t *testing.T, ctx context.Context, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}
