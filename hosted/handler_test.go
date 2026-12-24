package hosted

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// platformOf stands for the console, the sign-in service and the API of a region. It knows one
// token, and records the calls its API receives.
type platformOf struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
	// exchanged is the form the token address of the sign-in service received last.
	exchanged url.Values
	// checks counts the times the sign-in service was asked whose token it is.
	checks int
	// held, when set, keeps the API from answering until it is closed.
	held chan struct{}
	// slow is the time the API takes to answer.
	slow time.Duration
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
		answer(w, map[string]any{
			"userinfo_endpoint":      p.URL + "/oidc/v1/userinfo",
			"authorization_endpoint": p.URL + "/oauth/v2/authorize",
			"token_endpoint":         p.URL + "/oauth/v2/token",
		})
	})
	mux.HandleFunc("/oauth/v2/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		p.mu.Lock()
		p.exchanged = r.PostForm
		p.mu.Unlock()
		answer(w, map[string]any{"access_token": goodToken, "token_type": "Bearer", "expires_in": 3600, "refresh_token": "renew-1"})
	})
	mux.HandleFunc("/oidc/v1/userinfo", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.checks++
		p.mu.Unlock()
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
		if p.held != nil {
			<-p.held
		}
		time.Sleep(p.slow)
		answer(w, map[string]any{"envs": []any{map[string]any{"name": "nabc", "alias": "production", "type": "production"}}})
	})
	mux.HandleFunc("POST /api/auth-server/business-units", func(w http.ResponseWriter, r *http.Request) {
		var asked struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&asked)
		p.mu.Lock()
		p.calls = append(p.calls, r.Header.Get("Authorization")+" create "+asked.Name)
		p.mu.Unlock()
		answer(w, map[string]any{"data": map[string]any{"id": "bu-9", "name": asked.Name}})
	})
	mux.HandleFunc("POST /core/setup/", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.calls = append(p.calls, "setup "+r.URL.Path)
		p.mu.Unlock()
		answer(w, map[string]any{})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func hostedOn(t *testing.T, p *platformOf) *httptest.Server {
	t.Helper()
	return hostedWith(t, p, Config{})
}

// hostedWith starts the server with the settings given, at an address of its own.
func hostedWith(t *testing.T, p *platformOf, cfg Config) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg.PublicURL, cfg.PlatformURL, cfg.Version = server.URL, p.URL, "test"
		handler, err := NewHandler(r.Context(), cfg)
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
		Endpoint:             address,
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
	agent, err := agentAt(t, hostedOn(t, p).URL+Path, goodToken)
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

func TestAnAgentCreatesABusinessUnitAsTheConsoleDoes(t *testing.T) {
	p := newPlatform(t)
	agent, err := agentAt(t, hostedOn(t, p).URL+Path, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	created, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "bu_create", Arguments: map[string]any{"name": "payments"}})
	if err != nil || created.IsError {
		t.Fatalf("%v, %s", err, textOf(t, created))
	}
	if text := textOf(t, created); !strings.Contains(text, "bu-9") || !strings.Contains(text, "PAYMENTS") {
		t.Fatalf("bu_create = %s", text)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	want := []string{
		"Bearer " + goodToken + " create PAYMENTS",
		"setup /core/setup/projects/bu-9/provision",
		"setup /core/setup/users/self/ensure",
	}
	if strings.Join(p.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls = %q", p.calls)
	}
}

// browser is the browser of a user: it keeps the cookies and follows no redirection, so that
// each step of a sign-in can be read.
func browser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func registered(t *testing.T, address string, redirects ...string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"client_name": "Desk Agent", "redirect_uris": redirects})
	resp, err := http.Post(address+registerPath, "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var answer struct {
		ClientID string `json:"client_id"`
	}
	if resp.StatusCode != http.StatusCreated || json.NewDecoder(resp.Body).Decode(&answer) != nil || answer.ClientID == "" {
		t.Fatalf("registration answered %d", resp.StatusCode)
	}
	return answer.ClientID
}

var requestField = regexp.MustCompile(`name="request" value="([^"]+)"`)

const (
	agentReturn   = "https://agent.example.com/back"
	agentVerifier = "the-verifier-the-application-keeps-to-itself"
)

func brokered(t *testing.T, p *platformOf) *httptest.Server {
	t.Helper()
	return hostedWith(t, p, Config{ClientID: "mcp-client", Key: []byte("0123456789abcdef0123456789abcdef")})
}

// asked opens the page an application sends the user to, and gives the request of its form.
func asked(t *testing.T, user *http.Client, address, clientID string) string {
	t.Helper()
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {agentReturn},
		"state": {"agent-state"}, "code_challenge": {s256(agentVerifier)}, "code_challenge_method": {"S256"},
	}
	resp, err := user.Get(address + authorizePath + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	found := requestField.FindSubmatch(page)
	if resp.StatusCode != http.StatusOK || found == nil || !strings.Contains(string(page), "Desk Agent") || !strings.Contains(string(page), "agent.example.com") {
		t.Fatalf("the page answered %d:\n%s", resp.StatusCode, page)
	}
	return string(found[1])
}

func TestAnApplicationSignsTheUserInThroughTheServer(t *testing.T) {
	p := newPlatform(t)
	server := brokered(t, p)

	var metadata struct {
		Servers []string `json:"authorization_servers"`
	}
	resp, err := http.Get(server.URL + metadataPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&metadata)
	resp.Body.Close()
	if len(metadata.Servers) != 1 || metadata.Servers[0] != server.URL+Path {
		t.Fatalf("the applications are sent to %v to sign in", metadata.Servers)
	}

	clientID := registered(t, server.URL, agentReturn)
	user := browser(t)
	request := asked(t, user, server.URL, clientID)

	// The user continues: they are sent to the sign-in service, as the client of the server.
	resp, err = user.PostForm(server.URL+authorizePath, url.Values{"request": {request}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	toSignIn, _ := url.Parse(resp.Header.Get("Location"))
	sent := toSignIn.Query()
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(toSignIn.String(), p.URL+"/oauth/v2/authorize") ||
		sent.Get("client_id") != "mcp-client" || sent.Get("redirect_uri") != server.URL+callbackPath || sent.Get("code_challenge") == "" {
		t.Fatalf("%d, sent to %s", resp.StatusCode, toSignIn)
	}

	// The sign-in service sends them back with its code: the application gets one of the server.
	resp, err = user.Get(server.URL + callbackPath + "?" + url.Values{"code": {"code-of-the-service"}, "state": {sent.Get("state")}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	toAgent, _ := url.Parse(resp.Header.Get("Location"))
	code := toAgent.Query().Get("code")
	if !strings.HasPrefix(toAgent.String(), agentReturn) || toAgent.Query().Get("state") != "agent-state" || code == "" || code == "code-of-the-service" {
		t.Fatalf("sent back to %s", toAgent)
	}

	exchange := func(verifier string) (int, map[string]any) {
		resp, err := http.PostForm(server.URL+tokenPath, url.Values{
			"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {agentReturn}, "client_id": {clientID},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		answer := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&answer)
		return resp.StatusCode, answer
	}
	if status, answer := exchange("another-verifier"); status != http.StatusBadRequest || answer["error"] != "invalid_grant" {
		t.Fatalf("a code taken by another application was exchanged: %d %v", status, answer)
	}
	status, tokens := exchange(agentVerifier)
	if status != http.StatusOK || tokens["access_token"] != goodToken || tokens["refresh_token"] != "renew-1" {
		t.Fatalf("%d %v", status, tokens)
	}
	p.mu.Lock()
	got := p.exchanged
	p.mu.Unlock()
	if got.Get("code") != "code-of-the-service" || got.Get("client_id") != "mcp-client" || got.Get("redirect_uri") != server.URL+callbackPath ||
		s256(got.Get("code_verifier")) != sent.Get("code_challenge") {
		t.Fatalf("the sign-in service received %v", got)
	}

	agent, err := agentAt(t, server.URL+Path, tokens["access_token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	who, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "whoami", Arguments: map[string]any{}})
	if err != nil || who.IsError || !strings.Contains(textOf(t, who), "ops@example.com") {
		t.Fatalf("%v, %+v", err, who)
	}
}

func TestASignInIsRefusedWhenItIsNotTheUsersOwn(t *testing.T) {
	p := newPlatform(t)
	server := brokered(t, p)
	clientID := registered(t, server.URL, agentReturn)

	// A page that got a request from its own browser cannot have the user confirm it.
	request := asked(t, browser(t), server.URL, clientID)
	resp, err := browser(t).PostForm(server.URL+authorizePath, url.Values{"request": {request}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("confirmed from another browser: %d", resp.StatusCode)
	}

	// An application is only sent back to an address it registered.
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {"https://elsewhere.example.com/back"},
		"code_challenge": {s256(agentVerifier)}, "code_challenge_method": {"S256"},
	}
	resp, err = browser(t).Get(server.URL + authorizePath + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
		t.Errorf("an address that is not registered: %d, %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	for _, address := range []string{"http://agent.example.com/back", "javascript:alert(1)", "https://agent.example.com/back#part"} {
		body, _ := json.Marshal(map[string]any{"redirect_uris": []string{address}})
		resp, err := http.Post(server.URL+registerPath, "application/json", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s was registered: %d", address, resp.StatusCode)
		}
	}

	// A value sealed for one use is not taken for another: a client id is not a code.
	resp, err = http.PostForm(server.URL+tokenPath, url.Values{
		"grant_type": {"authorization_code"}, "code": {clientID}, "code_verifier": {agentVerifier}, "redirect_uri": {agentReturn},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a client id was exchanged as a code: %d", resp.StatusCode)
	}
}

func TestTheAddressOfTheServerSaysWhatToAddToAnApplication(t *testing.T) {
	p := newPlatform(t)
	server := hostedOn(t, p)
	resp, err := http.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), server.URL+Path) || !strings.Contains(string(page), p.URL) {
		t.Fatalf("%d\n%s", resp.StatusCode, page)
	}
	other, err := http.Get(server.URL + "/elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	other.Body.Close()
	if other.StatusCode != http.StatusNotFound {
		t.Errorf("an address the server does not have answered %d", other.StatusCode)
	}
}

func TestAPageOpenedTwiceInABrowserIsConfirmedFromEither(t *testing.T) {
	p := newPlatform(t)
	server := brokered(t, p)
	clientID := registered(t, server.URL, agentReturn)
	user := browser(t)
	first := asked(t, user, server.URL, clientID)
	second := asked(t, user, server.URL, clientID)
	for _, request := range []string{first, second} {
		resp, err := user.PostForm(server.URL+authorizePath, url.Values{"request": {request}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("a page of the same browser was refused: %d", resp.StatusCode)
		}
	}
}

func TestAnApplicationOfTheMachineIsNamedWithoutItsAddress(t *testing.T) {
	p := newPlatform(t)
	server := brokered(t, p)
	local := "http://127.0.0.1:53124/callback"
	clientID := registered(t, server.URL, local)
	user := browser(t)
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {local},
		"state": {"agent-state"}, "code_challenge": {s256(agentVerifier)}, "code_challenge_method": {"S256"},
	}
	request, _ := http.NewRequest(http.MethodGet, server.URL+authorizePath+"?"+q.Encode(), nil)
	request.Header.Set("Accept-Language", "fr-FR,fr;q=0.9,en;q=0.8")
	resp, err := user.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(page)
	if !strings.Contains(text, "Connecter Desk Agent") || !strings.Contains(text, "sur cet ordinateur") || strings.Contains(text, "127.0.0.1") {
		t.Fatalf("the page reads:\n%s", text)
	}

	// Cancelling sends the user back to the application, which learns that nothing was granted.
	found := requestField.FindSubmatch(page)
	resp, err = user.PostForm(server.URL+authorizePath, url.Values{"request": {string(found[1])}, "decision": {"cancel"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	back, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(back.String(), local) || back.Query().Get("error") != "access_denied" || back.Query().Get("state") != "agent-state" {
		t.Fatalf("%d, sent to %s", resp.StatusCode, back)
	}
}

func TestThePagesTakeTheThemeChosenOnTheSignInPages(t *testing.T) {
	server := hostedOn(t, newPlatform(t))
	for theme, class := range map[string]string{"dark": `class="dark"`, "light": `class="light"`, "system": "", "<script>": ""} {
		request, _ := http.NewRequest(http.MethodGet, server.URL+"/", nil)
		request.AddCookie(&http.Cookie{Name: themeCookie, Value: url.QueryEscape(theme)})
		resp, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		opening := string(page[:strings.Index(string(page), "<head>")])
		if class == "" && strings.Contains(opening, "class=") || class != "" && !strings.Contains(opening, class) {
			t.Errorf("with the theme %q the page opens with %s", theme, opening)
		}
		if !strings.Contains(string(page), termsURL) || !strings.Contains(string(page), privacyURL) {
			t.Error("the page does not link to the legal pages")
		}
	}
}

func TestThePagesCarryTheIconOfThePlatform(t *testing.T) {
	p := newPlatform(t)
	server := brokered(t, p)
	resp, err := http.Get(server.URL + iconPath)
	if err != nil {
		t.Fatal(err)
	}
	drawn, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(string(drawn), "#0F62FE") {
		t.Errorf("the icon is served as %q", resp.Header.Get("Content-Type"))
	}
	resp, err = http.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(shown), `<link rel="icon" type="image/svg+xml" href="`+iconPath+`">`) {
		t.Error("the page names no icon")
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "img-src 'self'") {
		t.Error("the page may not load its icon")
	}
}

func TestEveryAddressOfTheServerIsUnderItsPath(t *testing.T) {
	p := newPlatform(t)
	server := brokered(t, p)
	for _, address := range []string{metadataPath, Path + wellKnown + metadataName, authorizationServerPath, Path + wellKnown + authorizationServerName, healthPath, iconPath} {
		resp, err := http.Get(server.URL + address)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(address, Path) {
			t.Errorf("%s answered %d", address, resp.StatusCode)
		}
	}
	var metadata map[string]any
	resp, err := http.Get(server.URL + authorizationServerPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&metadata)
	resp.Body.Close()
	if metadata["issuer"] != server.URL+Path {
		t.Errorf("the issuer is %v", metadata["issuer"])
	}
	for _, name := range []string{"authorization_endpoint", "token_endpoint", "registration_endpoint"} {
		if address, _ := metadata[name].(string); !strings.HasPrefix(address, server.URL+Path+"/") {
			t.Errorf("%s is %v", name, metadata[name])
		}
	}

	// In a browser, the address of the endpoint says what it is for; an application gets its 401.
	request, _ := http.NewRequest(http.MethodGet, server.URL+Path, nil)
	request.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), server.URL+Path) {
		t.Errorf("a browser got %d", resp.StatusCode)
	}
	resp, err = http.Get(server.URL + Path)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("an application without a token got %d", resp.StatusCode)
	}
}

func TestTheAddressChoosesTheToolsAnnounced(t *testing.T) {
	p := newPlatform(t)
	server := hostedOn(t, p)
	names := func(address string) map[string]bool {
		t.Helper()
		agent, err := agentAt(t, address, goodToken)
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		listed, err := agent.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{"named " + agent.InitializeResult().ServerInfo.Name: true}
		for _, tool := range listed.Tools {
			found[tool.Name] = true
		}
		return found
	}
	for query, want := range map[string][]string{
		"":                                {"named rmia", "project_list", "resource_list", "cluster_list", "resource_apply"},
		"?toolsets=projects":              {"named rmia-projects", "project_list"},
		"?toolsets=projects,operations":   {"named rmia", "project_list", "resource_list", "resource_apply"},
		"?toolsets=infra&readonly=true":   {"named rmia-infra", "cluster_list"},
		"?toolsets=projects%2Coperations": {"named rmia", "project_list", "resource_list", "resource_apply"},
		"?readonly=true":                  {"named rmia", "project_list", "resource_list", "cluster_list"},
	} {
		found := names(server.URL + Path + query)
		if !found["whoami"] || !found["bu_list"] || !found["env_list"] {
			t.Errorf("%q lacks a common tool", query)
		}
		for _, name := range []string{"named rmia", "named rmia-projects", "named rmia-infra", "project_list", "resource_list", "cluster_list", "resource_apply"} {
			if found[name] != slices.Contains(want, name) {
				t.Errorf("%q: %s is %v", query, name, found[name])
			}
		}
	}
}

func TestTheAddressAsksForDiscovery(t *testing.T) {
	server := hostedOn(t, newPlatform(t))
	agent, err := agentAt(t, server.URL+Path+"?toolsets=projects&readonly=true&discovery=true", goodToken)
	if err != nil {
		t.Fatal(err)
	}
	if about := agent.InitializeResult().Instructions; !strings.Contains(about, "tool_search") {
		t.Errorf("the instructions do not say how to find a tool: %s", about)
	}
	listed, err := agent.ListTools(context.Background(), nil)
	if err != nil || len(listed.Tools) != 5 {
		t.Fatalf("%v, %d tools", err, len(listed.Tools))
	}
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		answer, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return answer.Content[0].(*mcp.TextContent).Text, answer.IsError
	}
	direct, failed := call("env_list", map[string]any{"business_unit": "bu-1"})
	if failed {
		t.Fatal(direct)
	}
	if text, failed := call("tool_call", map[string]any{"name": "env_list", "arguments": map[string]any{"business_unit": "bu-1"}}); failed || text != direct {
		t.Errorf("tool_call answered %q, a direct call %q", text, direct)
	}
	for _, name := range []string{"project_write", "resource_list"} {
		if text, failed := call("tool_call", map[string]any{"name": name}); !failed {
			t.Errorf("%s ran: %s", name, text)
		}
	}
}

func TestTheHeaderChoosesTheToolsUnlessTheAddressDoes(t *testing.T) {
	server := hostedOn(t, newPlatform(t))
	for query, want := range map[string]string{"": "rmia-operations", "?toolsets=infra": "rmia-infra"} {
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
		request, _ := http.NewRequest(http.MethodPost, server.URL+Path+query, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+goodToken)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("X-RMIA-Toolsets", "operations")
		resp, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		answer, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(answer), `"name":"`+want+`"`) {
			t.Errorf("%q answered %s", query, answer)
		}
	}
}

func TestAnUnknownToolsetIsRefusedWithTheValidOnes(t *testing.T) {
	server := hostedOn(t, newPlatform(t))
	for query, want := range map[string]string{
		"?toolsets=projects,common": "projects, operations, infra",
		"?toolsets=projets":         "projects, operations, infra",
		"?readonly=oui":             "true or false",
		"?discovery=oui":            "discovery is true or false",
	} {
		resp, err := http.Post(server.URL+Path+query, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		var answer struct {
			Error struct{ Message string }
		}
		_ = json.NewDecoder(resp.Body).Decode(&answer)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(answer.Error.Message, want) {
			t.Errorf("%q answered %d, %q", query, resp.StatusCode, answer.Error.Message)
		}
	}
}
