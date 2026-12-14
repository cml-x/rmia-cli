package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cml-x/rmia-cli/internal/config"
)

func idToken(claims map[string]any) string {
	payload, _ := json.Marshal(claims)
	return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

// issuer serves the discovery, the device grant, and a token endpoint that answers the device
// code and the refresh token.
func issuer(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"device_authorization_endpoint": srv.URL + "/device",
				"token_endpoint":                srv.URL + "/token",
			})
		case "/device":
			_ = r.ParseForm()
			if r.Form.Get("client_id") != "cli" || !strings.Contains(r.Form.Get("scope"), "offline_access") {
				t.Errorf("device form = %v", r.Form)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code": "dc", "user_code": "ABCD-EFGH", "verification_uri": srv.URL + "/activate", "interval": 1, "expires_in": 60,
			})
		case "/token":
			_ = r.ParseForm()
			switch r.Form.Get("grant_type") {
			case "urn:ietf:params:oauth:grant-type:device_code":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "at1", "refresh_token": "rt1", "token_type": "Bearer", "expires_in": 3600,
					"id_token": idToken(map[string]any{"email": "ops@example.com"}),
				})
			case "refresh_token":
				if r.Form.Get("refresh_token") != "rt1" || r.Form.Get("client_id") != "cli" {
					t.Errorf("refresh form = %v", r.Form)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at2", "token_type": "Bearer", "expires_in": 3600})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	return srv
}

func TestDeviceLoginThenRefresh(t *testing.T) {
	srv := issuer(t)
	defer srv.Close()
	var shown strings.Builder
	creds, err := DeviceLogin{HTTP: srv.Client(), Out: &shown}.Login(context.Background(),
		config.Profile{Issuer: srv.URL, ClientID: "cli", APIURL: "https://api.example.com", Scopes: []string{"openid", "offline_access"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown.String(), "ABCD-EFGH") {
		t.Fatalf("shown = %q", shown.String())
	}
	if creds.AccessToken != "at1" || creds.RefreshToken != "rt1" || creds.Profile.TokenURL != srv.URL+"/token" {
		t.Fatalf("creds = %+v", creds)
	}
	claims, err := Claims(creds.IDToken)
	if err != nil || claims["email"] != "ops@example.com" {
		t.Fatalf("claims = %v, %v", claims, err)
	}

	store := FileStore{Path: filepath.Join(t.TempDir(), "credentials.json")}
	if err := store.Save(creds); err != nil {
		t.Fatal(err)
	}
	later := func() time.Time { return time.Now().Add(2 * time.Hour) }
	token, err := StoredTokens{Store: store, HTTP: srv.Client(), Now: later}.AccessToken(context.Background())
	if err != nil || token != "at2" {
		t.Fatalf("token = %q, %v", token, err)
	}
	saved, _ := store.Load()
	if saved.AccessToken != "at2" || saved.RefreshToken != "rt1" || saved.IDToken != creds.IDToken {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestLoginWithoutSettingsSaysHowToGetThem(t *testing.T) {
	_, err := DeviceLogin{HTTP: http.DefaultClient, Out: io.Discard}.Login(context.Background(), config.Profile{Issuer: "https://auth.example.com"})
	if err == nil || !strings.Contains(err.Error(), "rmia config init") {
		t.Fatalf("err = %v", err)
	}
}

func TestStoreWithoutFileMeansNotSignedIn(t *testing.T) {
	store := FileStore{Path: filepath.Join(t.TempDir(), "none.json")}
	if _, err := store.Load(); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err = %v", err)
	}
	if err := store.Delete(); err != nil {
		t.Fatal(err)
	}
}
