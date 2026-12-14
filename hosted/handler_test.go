package hosted

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// platformOf stands for the console, the sign-in service and the API of a region. It knows one
// token, and records the calls its API receives.
type platformOf struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
}

const goodToken = "token-of-ops"

func newPlatform(t *testing.T) *platformOf {
	t.Helper()
	p := &platformOf{}
	mux := http.NewServeMux()
	answer := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/cli", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"issuer": p.URL, "clientId": "cli", "apiUrl": p.URL, "scopes": []string{"openid", "email"}})
	})
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"userinfo_endpoint": p.URL + "/oidc/v1/userinfo"})
	})
	mux.HandleFunc("/oidc/v1/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+goodToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		answer(w, map[string]any{
			"sub": "user-1", "email": "ops@example.com",
			"urn:zitadel:iam:user:resourceowner:id": "org-1", "urn:zitadel:iam:user:resourceowner:name": "Acme",
		})
	})
	mux.HandleFunc("/cloud/v1/environments", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.calls = append(p.calls, r.Header.Get("Authorization")+" "+r.URL.RawQuery+" "+strings.Join(r.Header.Values("X-Project"), ","))
		p.mu.Unlock()
		answer(w, map[string]any{"envs": []any{map[string]any{"name": "nabc", "alias": "production", "type": "production"}}})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func hostedOn(t *testing.T, p *platformOf) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, err := NewHandler(r.Context(), Config{PublicURL: server.URL, PlatformURL: p.URL, Version: "test"})
		if err != nil {
			t.Error(err)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

type withToken struct{ token string }

func (c withToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if c.token != "" {
		r.Header.Set("Authorization", "Bearer "+c.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func agentAt(t *testing.T, address, token string) (*mcp.ClientSession, error) {
	t.Helper()
	transport := &mcp.StreamableClientTransport{
		Endpoint:             address + Path,
		HTTPClient:           &http.Client{Transport: withToken{token}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(context.Background(), transport, nil)
	if err == nil {
		t.Cleanup(func() { _ = session.Close() })
	}
	return session, err
}

func textOf(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content = %+v", result.Content[0])
	}
	return text.Text
}

func TestWithoutATokenTheAgentIsToldWhereToSignIn(t *testing.T) {
	p := newPlatform(t)
	server := hostedOn(t, p)
	for name, token := range map[string]string{"no token": "", "a token the sign-in service refuses": "stolen"} {
		req, _ := http.NewRequest(http.MethodPost, server.URL+Path, strings.NewReader("{}"))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		challenge := resp.Header.Get("WWW-Authenticate")
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(challenge, server.URL+metadataPath) {
			t.Errorf("%s: %d, WWW-Authenticate = %q", name, resp.StatusCode, challenge)
		}
	}

	resp, err := http.Get(server.URL + metadataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var metadata struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
		Scopes   []string `json:"scopes_supported"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.Resource != server.URL+Path || len(metadata.Servers) != 1 || metadata.Servers[0] != p.URL || len(metadata.Scopes) != 2 {
		t.Fatalf("metadata = %+v", metadata)
	}
}

func TestAToolActsWithTheTokenOfItsCaller(t *testing.T) {
	p := newPlatform(t)
	agent, err := agentAt(t, hostedOn(t, p).URL, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	who, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "whoami", Arguments: map[string]any{}})
	if err != nil || who.IsError {
		t.Fatalf("%v, %+v", err, who)
	}
	if text := textOf(t, who); !strings.Contains(text, "ops@example.com") || !strings.Contains(text, "Acme (org-1)") {
		t.Fatalf("whoami = %s", text)
	}

	without, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "env_list", Arguments: map[string]any{}})
	if err != nil || !without.IsError || !strings.Contains(textOf(t, without), "business") {
		t.Fatalf("without a business unit: %v, %+v", err, without)
	}

	listed, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "env_list", Arguments: map[string]any{"business_unit": "bu-1"}})
	if err != nil || listed.IsError {
		t.Fatalf("%v, %s", err, textOf(t, listed))
	}
	if !strings.Contains(textOf(t, listed), "production") {
		t.Fatalf("env_list = %s", textOf(t, listed))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) != 1 || !strings.HasPrefix(p.calls[0], "Bearer "+goodToken+" ") {
		t.Fatalf("calls = %q", p.calls)
	}
}
