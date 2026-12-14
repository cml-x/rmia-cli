package hosted

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The sign-in service knows one client, with one return address: the /callback of this server.
// The applications of the agents each have their own return address, and it does not register
// them. So this server stands between the two: an application registers here and signs the
// user in here, and the server signs the user in to the sign-in service as its one client, then
// hands the application the tokens it got. The tokens are those of the sign-in service.
const (
	authorizationServerPath = "/.well-known/oauth-authorization-server"
	registerPath            = "/register"
	authorizePath           = "/authorize"
	callbackPath            = "/callback"
	tokenPath               = "/token"

	askFor      = 10 * time.Minute
	signInFor   = 10 * time.Minute
	codeFor     = 5 * time.Minute
	maxForm     = 64 << 10
	consentName = "rmia_mcp_consent"
)

// client is an application of an agent, as it registered. Its id is this value, sealed.
type client struct {
	sealed
	Name      string   `json:"n,omitempty"`
	Redirects []string `json:"r"`
}

// ask is a sign-in an application asked for, shown to the user before it starts. Nonce is
// also in a cookie of the browser that saw the page, so that no other page can confirm it.
type ask struct {
	sealed
	Redirect  string `json:"r"`
	State     string `json:"s,omitempty"`
	Challenge string `json:"c"`
	Nonce     string `json:"n"`
}

// underWay is a sign-in sent to the sign-in service: it comes back as the state of /callback.
type underWay struct {
	sealed
	Redirect  string `json:"r"`
	State     string `json:"s,omitempty"`
	Challenge string `json:"c"`
	Verifier  string `json:"v"`
}

// grant is the code handed to the application: the code of the sign-in service and what
// proves, at /token, that the application asking is the one that started.
type grant struct {
	sealed
	Redirect  string `json:"r"`
	Challenge string `json:"c"`
	Code      string `json:"z"`
	Verifier  string `json:"v"`
}

type broker struct {
	public   string
	clientID string
	scopes   []string
	signIn   *signIn
	seals    *sealer
}

func (b *broker) routes(mux *http.ServeMux) {
	mux.HandleFunc(authorizationServerPath, open(b.metadata))
	mux.HandleFunc(registerPath, open(b.register))
	mux.HandleFunc(tokenPath, open(b.token))
	mux.HandleFunc(authorizePath, b.authorize)
	mux.HandleFunc(callbackPath, b.callback)
}

// open lets a page of another site read an answer that depends on no cookie.
func open(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, MCP-Protocol-Version")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func (b *broker) metadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                b.public,
		"authorization_endpoint":                b.public + authorizePath,
		"token_endpoint":                        b.public + tokenPath,
		"registration_endpoint":                 b.public + registerPath,
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      b.scopes,
	})
}

// redirectAllowed tells whether an application may be sent back to an address: over https, to
// this machine over http, or to an application of the machine by its own scheme.
func redirectAllowed(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme == "" || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u.Host != ""
	case "http":
		host := u.Hostname()
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	case "javascript", "data", "file", "vbscript", "blob", "about":
		return false
	}
	return true
}

func (b *broker) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var asked struct {
		Name      string   `json:"client_name"`
		Redirects []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxForm)).Decode(&asked); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the registration is not a JSON object")
		return
	}
	if len(asked.Redirects) == 0 || len(asked.Redirects) > 10 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "give between one and ten redirect_uris")
		return
	}
	for _, address := range asked.Redirects {
		if !redirectAllowed(address) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", address+" is not an address an application can be sent back to")
			return
		}
	}
	if len(asked.Name) > 100 {
		asked.Name = asked.Name[:100]
	}
	id, err := b.seals.seal(client{sealed: sealed{Kind: "client"}, Name: asked.Name, Redirects: asked.Redirects})
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "the registration failed")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                asked.Name,
		"redirect_uris":              asked.Redirects,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

var consentPage = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sign in to RMIA Platform</title>
<style>
body { margin: 0; font-family: "IBM Plex Sans", system-ui, sans-serif; background: #f4f4f4; color: #161616; }
main { max-width: 30rem; margin: 10vh auto; padding: 2rem; background: #ffffff; border-top: 4px solid #0f62fe; }
h1 { font-size: 1.25rem; font-weight: 600; margin: 0 0 1rem; }
p { line-height: 1.5; margin: 0 0 1rem; }
code { font-family: "IBM Plex Mono", monospace; background: #f4f4f4; padding: 0 .25rem; overflow-wrap: anywhere; }
button { font: inherit; color: #ffffff; background: #0f62fe; border: 0; padding: .75rem 1rem; cursor: pointer; }
button:hover { background: #0353e9; }
button:focus-visible { outline: 2px solid #161616; outline-offset: 2px; }
</style>
</head>
<body>
<main>
<h1>An application asks to act on RMIA Platform in your name</h1>
<p>{{if .Name}}<strong>{{.Name}}</strong>{{else}}An application{{end}} will be able to read and change what your account can, through the tools of RMIA Platform.</p>
<p>After you sign in, you are sent back to <code>{{.Return}}</code>. Continue only if you started this from that application.</p>
<form method="post" action="{{.Action}}">
<input type="hidden" name="request" value="{{.Request}}">
<button type="submit">Continue to sign in</button>
</form>
</main>
</body>
</html>`))

func plainError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message+"\n")
}

func random() (string, error) {
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorize shows the user which application asks (GET), then, once they continue from that
// same browser (POST), sends them to the sign-in service.
func (b *broker) authorize(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		b.showAsk(w, r)
	case http.MethodPost:
		b.startSignIn(w, r)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (b *broker) showAsk(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var app client
	if err := b.seals.open(q.Get("client_id"), "client", &app); err != nil {
		plainError(w, http.StatusBadRequest, "This application is not registered with this server.")
		return
	}
	redirect := q.Get("redirect_uri")
	registered := false
	for _, address := range app.Redirects {
		registered = registered || address == redirect
	}
	if !registered {
		plainError(w, http.StatusBadRequest, "The return address is not one this application registered.")
		return
	}
	if q.Get("response_type") != "code" || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		b.back(w, r, redirect, q.Get("state"), url.Values{"error": {"invalid_request"}, "error_description": {"response_type=code with a code_challenge and code_challenge_method=S256 is needed"}})
		return
	}
	// The value of the browser is kept from one page to the next: a page opened twice, by a
	// second tab or by a browser that loads a link ahead, stays confirmable in each.
	nonce := ""
	if cookie, err := r.Cookie(consentName); err == nil && len(cookie.Value) == base64.RawURLEncoding.EncodedLen(32) {
		nonce = cookie.Value
	}
	if nonce == "" {
		drawn, err := random()
		if err != nil {
			plainError(w, http.StatusInternalServerError, "The sign-in could not start.")
			return
		}
		nonce = drawn
	}
	request, err := b.seals.seal(ask{
		sealed:   sealed{Kind: "ask", Expires: time.Now().Add(askFor)},
		Redirect: redirect, State: q.Get("state"), Challenge: q.Get("code_challenge"), Nonce: nonce,
	})
	if err != nil {
		plainError(w, http.StatusInternalServerError, "The sign-in could not start.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: consentName, Value: nonce, Path: authorizePath, MaxAge: int(askFor.Seconds()),
		HttpOnly: true, Secure: strings.HasPrefix(b.public, "https://"), SameSite: http.SameSiteLaxMode,
	})
	back, _ := url.Parse(redirect)
	shown := back.Scheme + "://" + back.Host
	if back.Host == "" {
		shown = back.Scheme + ":"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self' "+b.signIn.issuer+"; frame-ancestors 'none'")
	_ = consentPage.Execute(w, map[string]string{"Name": app.Name, "Return": shown, "Action": authorizePath, "Request": request})
}

func (b *broker) startSignIn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	var asked ask
	if err := b.seals.open(r.PostFormValue("request"), "ask", &asked); err != nil {
		plainError(w, http.StatusBadRequest, "This sign-in is no longer valid. Start again from the application.")
		return
	}
	cookie, err := r.Cookie(consentName)
	if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(asked.Nonce)) != 1 {
		plainError(w, http.StatusBadRequest, "This sign-in was not started from this browser. Start again from the application.")
		return
	}
	found, err := b.signIn.discover(r.Context())
	if err != nil || found.Authorization == "" {
		plainError(w, http.StatusBadGateway, "The sign-in service cannot be reached.")
		return
	}
	verifier, err := random()
	if err != nil {
		plainError(w, http.StatusInternalServerError, "The sign-in could not start.")
		return
	}
	state, err := b.seals.seal(underWay{
		sealed:   sealed{Kind: "sign-in", Expires: time.Now().Add(signInFor)},
		Redirect: asked.Redirect, State: asked.State, Challenge: asked.Challenge, Verifier: verifier,
	})
	if err != nil {
		plainError(w, http.StatusInternalServerError, "The sign-in could not start.")
		return
	}
	to, err := url.Parse(found.Authorization)
	if err != nil {
		plainError(w, http.StatusBadGateway, "The sign-in service cannot be reached.")
		return
	}
	q := to.Query()
	q.Set("response_type", "code")
	q.Set("client_id", b.clientID)
	q.Set("redirect_uri", b.public+callbackPath)
	q.Set("scope", strings.Join(b.scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", s256(verifier))
	q.Set("code_challenge_method", "S256")
	to.RawQuery = q.Encode()
	http.Redirect(w, r, to.String(), http.StatusSeeOther)
}

// back sends the browser to the application, with what it waits for.
func (b *broker) back(w http.ResponseWriter, r *http.Request, redirect, state string, with url.Values) {
	to, err := url.Parse(redirect)
	if err != nil {
		plainError(w, http.StatusBadRequest, "The return address of the application cannot be read.")
		return
	}
	q := to.Query()
	for name, values := range with {
		q[name] = values
	}
	if state != "" {
		q.Set("state", state)
	}
	to.RawQuery = q.Encode()
	http.Redirect(w, r, to.String(), http.StatusSeeOther)
}

// callback is where the sign-in service sends the user back. The code it gives goes to the
// application sealed with what /token needs to exchange it.
func (b *broker) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var started underWay
	if err := b.seals.open(q.Get("state"), "sign-in", &started); err != nil {
		plainError(w, http.StatusBadRequest, "This sign-in is no longer valid. Start again from the application.")
		return
	}
	if failure := q.Get("error"); failure != "" {
		b.back(w, r, started.Redirect, started.State, url.Values{"error": {failure}, "error_description": {q.Get("error_description")}})
		return
	}
	if q.Get("code") == "" {
		b.back(w, r, started.Redirect, started.State, url.Values{"error": {"server_error"}, "error_description": {"the sign-in service gave no code"}})
		return
	}
	code, err := b.seals.seal(grant{
		sealed:   sealed{Kind: "code", Expires: time.Now().Add(codeFor)},
		Redirect: started.Redirect, Challenge: started.Challenge, Code: q.Get("code"), Verifier: started.Verifier,
	})
	if err != nil {
		b.back(w, r, started.Redirect, started.State, url.Values{"error": {"server_error"}})
		return
	}
	b.back(w, r, started.Redirect, started.State, url.Values{"code": {code}})
}

// token exchanges the code of an application, or renews its tokens, with the sign-in service,
// and answers what it answered.
func (b *broker) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	form := url.Values{"client_id": {b.clientID}}
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		var given grant
		if err := b.seals.open(r.PostFormValue("code"), "code", &given); err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is not valid, or no longer")
			return
		}
		proof := s256(r.PostFormValue("code_verifier"))
		if subtle.ConstantTimeCompare([]byte(proof), []byte(given.Challenge)) != 1 || r.PostFormValue("redirect_uri") != given.Redirect {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code_verifier or the redirect_uri is not the one of this sign-in")
			return
		}
		form.Set("grant_type", "authorization_code")
		form.Set("code", given.Code)
		form.Set("code_verifier", given.Verifier)
		form.Set("redirect_uri", b.public+callbackPath)
	case "refresh_token":
		if r.PostFormValue("refresh_token") == "" {
			oauthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is needed")
			return
		}
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", r.PostFormValue("refresh_token"))
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "authorization_code or refresh_token")
		return
	}
	found, err := b.signIn.discover(r.Context())
	if err != nil || found.Token == "" {
		oauthError(w, http.StatusBadGateway, "server_error", "the sign-in service cannot be reached")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, found.Token, strings.NewReader(form.Encode()))
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "the exchange failed")
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := b.signIn.http.Do(req)
	if err != nil {
		oauthError(w, http.StatusBadGateway, "server_error", "the sign-in service cannot be reached")
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
}
