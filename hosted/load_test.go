package hosted

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
			agent, err := agentAt(t, server.URL+Path, goodToken)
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
	// The place is given back just after the answer of the first call is written: a call that
	// arrives in between is refused, and tries again as an agent does.
	deadline = time.Now().Add(10 * time.Second)
	for {
		third, err := call(server.URL, listEnvironments)
		if err != nil {
			t.Fatal(err)
		}
		third.Body.Close()
		if third.StatusCode == http.StatusOK {
			break
		}
		if third.StatusCode != http.StatusServiceUnavailable || time.Now().After(deadline) {
			t.Fatalf("once the place is free: %d", third.StatusCode)
		}
		time.Sleep(10 * time.Millisecond)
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

// TestLoadByLevels is the load bench of the server: RMIA_LOAD=1 go test ./hosted -run LoadByLevels -v.
// Each level sends that many calls at the same moment to one server, whose platform takes 200 ms
// to answer, and prints what failed and the memory the calls held.
func TestLoadByLevels(t *testing.T) {
	if os.Getenv("RMIA_LOAD") == "" {
		t.Skip("set RMIA_LOAD=1 to run the load bench")
	}
	p := newPlatform(t)
	p.slow = 200 * time.Millisecond
	server := serving(t, p, Config{MaxAtOnce: 100000})
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 10000
	// Thousands of connections opened in the same instant overflow the queue of a listening
	// socket of the machine: the bench dials again, as a gateway in front of the server keeps
	// its connections open.
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (conn net.Conn, err error) {
		for range 200 {
			if conn, err = dialer.DialContext(ctx, network, address); err == nil {
				return conn, nil
			}
			time.Sleep(25 * time.Millisecond)
		}
		return nil, err
	}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Minute}

	for _, level := range []int{100, 500, 1000} {
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		var peak atomic.Uint64
		done := make(chan struct{})
		go func() {
			for {
				select {
				case <-done:
					return
				case <-time.After(20 * time.Millisecond):
					var now runtime.MemStats
					runtime.ReadMemStats(&now)
					if now.HeapInuse > peak.Load() {
						peak.Store(now.HeapInuse)
					}
				}
			}
		}()
		var wg sync.WaitGroup
		var failed atomic.Int64
		var slowest atomic.Int64
		var mu sync.Mutex
		reasons := map[string]int{}
		why := func(reason string) {
			mu.Lock()
			reasons[reason]++
			mu.Unlock()
		}
		gate := make(chan struct{})
		for range level {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req, _ := http.NewRequest(http.MethodPost, server.URL+Path, strings.NewReader(listEnvironments))
				req.Header.Set("Authorization", "Bearer "+goodToken)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				<-gate
				began := time.Now()
				resp, err := client.Do(req)
				if err != nil {
					failed.Add(1)
					why(firstWords(err.Error()))
					return
				}
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "production") {
					failed.Add(1)
					why(resp.Status + " " + firstWords(string(body)))
				}
				if took := time.Since(began).Milliseconds(); took > slowest.Load() {
					slowest.Store(took)
				}
			}()
		}
		began := time.Now()
		close(gate)
		wg.Wait()
		close(done)
		held := int64(peak.Load()) - int64(before.HeapInuse)
		t.Logf("%5d calls at once: %d failed, all served in %d ms, slowest %d ms, heap held %d MiB (%d KiB a call; client and stand-in platform included)",
			level, failed.Load(), time.Since(began).Milliseconds(), slowest.Load(), held>>20, held/int64(level)>>10)
		for reason, times := range reasons {
			t.Logf("        %d x %s", times, reason)
		}
	}
}

func firstWords(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if i := strings.LastIndex(text, ": "); i >= 0 && len(text) > 90 {
		text = text[i+2:]
	}
	if len(text) > 90 {
		text = text[:90]
	}
	return text
}
