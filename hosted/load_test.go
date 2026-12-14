package hosted

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serving starts one server that lives as long as the test, as the deployed one does: what it
// keeps between two calls is kept.
func serving(t *testing.T, p *platformOf, cfg Config) *httptest.Server {
	t.Helper()
	var handler http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(server.Close)
	cfg.PublicURL, cfg.PlatformURL, cfg.Version = server.URL, p.URL, "test"
	built, err := NewHandler(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	handler = built
	return server
}

const listEnvironments = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"env_list","arguments":{"business_unit":"bu-1"}}}`

func call(address, body string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, address+Path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+goodToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	return http.DefaultClient.Do(req)
}

func TestManyAgentsAreServedTogetherAndTheirTokenIsCheckedOnce(t *testing.T) {
	p := newPlatform(t)
	server := serving(t, p, Config{})
	const agents, callsEach = 30, 3

	var wg sync.WaitGroup
	failures := make(chan string, agents*callsEach)
	for range agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			agent, err := agentAt(t, server.URL, goodToken)
			if err != nil {
				failures <- err.Error()
				return
			}
			for range callsEach {
				listed, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "env_list", Arguments: map[string]any{"business_unit": "bu-1"}})
				switch {
				case err != nil:
					failures <- err.Error()
				case listed.IsError || !strings.Contains(textOf(t, listed), "production"):
					failures <- textOf(t, listed)
				}
			}
		}()
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Errorf("a call failed: %s", failure)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) != agents*callsEach {
		t.Errorf("the API received %d calls, want %d", len(p.calls), agents*callsEach)
	}
	// One token, known for a minute: the calls that arrive together share one check.
	if p.checks != 1 {
		t.Errorf("the sign-in service was asked %d times, want 1", p.checks)
	}
}

func TestACallOverTheLimitIsToldToComeBack(t *testing.T) {
	p := newPlatform(t)
	p.held = make(chan struct{})
	server := serving(t, p, Config{MaxAtOnce: 1})

	first := make(chan int, 1)
	go func() {
		resp, err := call(server.URL, listEnvironments)
		if err != nil {
			first <- 0
			return
		}
		resp.Body.Close()
		first <- resp.StatusCode
	}()
	// The first call holds the only place once the API has received it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		p.mu.Lock()
		received := len(p.calls)
		p.mu.Unlock()
		if received == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first call never reached the API")
		}
		time.Sleep(10 * time.Millisecond)
	}

	second, err := call(server.URL, listEnvironments)
	if err != nil {
		t.Fatal(err)
	}
	second.Body.Close()
	if second.StatusCode != http.StatusServiceUnavailable || second.Header.Get("Retry-After") == "" {
		t.Fatalf("over the limit: %d, Retry-After %q", second.StatusCode, second.Header.Get("Retry-After"))
	}

	close(p.held)
	if status := <-first; status != http.StatusOK {
		t.Fatalf("the call under way answered %d", status)
	}
	third, err := call(server.URL, listEnvironments)
	if err != nil {
		t.Fatal(err)
	}
	third.Body.Close()
	if third.StatusCode != http.StatusOK {
		t.Fatalf("once the place is free: %d", third.StatusCode)
	}
}

func TestACallLargerThanTheLimitIsRefused(t *testing.T) {
	p := newPlatform(t)
	server := serving(t, p, Config{MaxBody: 1024})

	large := strings.Replace(listEnvironments, "bu-1", strings.Repeat("x", 4096), 1)
	resp, err := call(server.URL, large)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Fatalf("a call of %d bytes was accepted: %d", len(large), resp.StatusCode)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) != 0 {
		t.Fatalf("the API was called: %q", p.calls)
	}
}

func BenchmarkOneCall(b *testing.B) {
	p := newPlatform(&testing.T{})
	var handler http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	defer server.Close()
	defer p.Close()
	built, err := NewHandler(context.Background(), Config{PublicURL: server.URL, PlatformURL: p.URL, Version: "test"})
	if err != nil {
		b.Fatal(err)
	}
	handler = built
	b.ResetTimer()
	for b.Loop() {
		resp, err := call(server.URL, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`)
		if err != nil {
			b.Fatal(err)
		}
		resp.Body.Close()
	}
}
