package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
)

// A sign-in service that approves at once, and checks the PKCE verifier against the challenge.
func pkceIssuer(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	challenges := map[string]string{}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token"})
		case "/authorize":
			q := r.URL.Query()
			if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cli" || q.Get("response_type") != "code" {
				t.Errorf("authorize = %v", q)
			}
			challenges["c0de"] = q.Get("code_challenge")
			back, _ := url.Parse(q.Get("redirect_uri"))
			if back.Hostname() != "127.0.0.1" {
				t.Errorf("redirect = %s", back)
			}
			back.RawQuery = url.Values{"code": {"c0de"}, "state": {q.Get("state")}}.Encode()
			http.Redirect(w, r, back.String(), http.StatusFound)
		case "/token":
			_ = r.ParseForm()
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "c0de" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenges["c0de"] {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "rt", "token_type": "Bearer", "expires_in": 3600, "id_token": "h.e30.s"})
		}
	}))
	return srv
}

func TestBrowserLoginWithPKCE(t *testing.T) {
	srv := pkceIssuer(t)
	defer srv.Close()
	// The browser: follows the sign-in page to the loopback address of the CLI.
	open := func(u string) error {
		go func() {
			resp, err := http.Get(u)
			if err != nil {
				t.Errorf("browser: %v", err)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if !strings.Contains(string(body), "You are signed in") {
				t.Errorf("page = %s", body)
			}
		}()
		return nil
	}
	creds, err := BrowserLogin{HTTP: srv.Client(), Out: io.Discard, Open: open}.Login(context.Background(),
		config.Profile{Issuer: srv.URL, ClientID: "cli", APIURL: "https://api.example.com", Scopes: []string{"openid", "offline_access"}})
	if err != nil {
		t.Fatal(err)
	}
	if creds.AccessToken != "at" || creds.RefreshToken != "rt" || creds.Profile.TokenURL != srv.URL+"/token" {
		t.Fatalf("creds = %+v", creds)
	}
}

func TestBrowserLoginRefusesAnAnswerOfAnotherRequest(t *testing.T) {
	srv := pkceIssuer(t)
	defer srv.Close()
	open := func(u string) error {
		go func() {
			parsed, _ := url.Parse(u)
			back, _ := url.Parse(parsed.Query().Get("redirect_uri"))
			back.RawQuery = "code=c0de&state=forged"
			resp, err := http.Get(back.String())
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	_, err := BrowserLogin{HTTP: srv.Client(), Out: io.Discard, Open: open}.Login(context.Background(),
		config.Profile{Issuer: srv.URL, ClientID: "cli", Scopes: []string{"openid"}})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("err = %v", err)
	}
}

func TestTheSignInPageFollowsThePagesOfThePlatform(t *testing.T) {
	srv := pkceIssuer(t)
	defer srv.Close()
	open := func(u string) error {
		go func() {
			request, _ := http.NewRequest(http.MethodGet, u, nil)
			request.Header.Set("Accept-Language", "fr-FR,fr;q=0.9")
			resp, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Errorf("browser: %v", err)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			for _, want := range []string{"Vous êtes connecté", `lang="fr"`, `href="data:image/svg&#43;xml;base64,`, "https://legal.rmia.io/terms-of-service"} {
				if !strings.Contains(string(body), want) {
					t.Errorf("the page lacks %q", want)
				}
			}
			if policy := resp.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "img-src data:") {
				t.Errorf("the page may not show its icon: %s", policy)
			}
		}()
		return nil
	}
	if _, err := (BrowserLogin{HTTP: srv.Client(), Out: io.Discard, Open: open}).Login(context.Background(),
		config.Profile{Issuer: srv.URL, ClientID: "cli", APIURL: "https://api.example.com", Scopes: []string{"openid"}}); err != nil {
		t.Fatal(err)
	}
}
