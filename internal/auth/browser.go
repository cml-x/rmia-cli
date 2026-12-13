package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/oauth2"

	"github.com/cml-x/rmia-cli/internal/config"
)

// BrowserLogin signs the user in as the console does: the authorization code flow with PKCE
// (S256). The sign-in page opens in the browser and redirects to a loopback address the CLI
// listens on for that one answer.
type BrowserLogin struct {
	HTTP *http.Client
	Out  io.Writer
	// Open shows the URL in the user's browser. The URL is printed as well, in case it fails.
	Open func(url string) error
	// Port of the loopback address, registered with the redirection; 0 for any free port.
	Port    int
	Timeout time.Duration
}

const callbackPath = "/cli/callback"

func (b BrowserLogin) Login(ctx context.Context, profile config.Profile) (Credentials, error) {
	if profile.ClientID == "" {
		return Credentials{}, fmt.Errorf("no client id for %s: give --client-id", profile.Issuer)
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, b.HTTP)
	endpoints, err := discover(ctx, b.HTTP, profile.Issuer)
	if err != nil {
		return Credentials{}, err
	}
	if endpoints.AuthURL == "" {
		return Credentials{}, fmt.Errorf("%s offers no browser sign-in", profile.Issuer)
	}
	profile.TokenURL = endpoints.TokenURL

	// Loopback only: nothing outside this machine can reach the listener.
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(b.Port)))
	if err != nil {
		return Credentials{}, fmt.Errorf("no local port for the sign-in answer: %w", err)
	}
	defer listener.Close()
	cfg := oauth2Config(profile, endpoints)
	cfg.RedirectURL = fmt.Sprintf("http://%s%s", listener.Addr().String(), callbackPath)

	state, err := randomString()
	if err != nil {
		return Credentials{}, err
	}
	verifier := oauth2.GenerateVerifier()
	authURL := cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))

	codes := make(chan string, 1)
	failures := make(chan error, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != callbackPath {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		switch {
		case q.Get("state") != state:
			answer(w, http.StatusBadRequest, "This answer does not belong to the sign-in under way. Run rmia login again.")
			failures <- errors.New("the sign-in answer does not match the request")
		case q.Get("error") != "":
			answer(w, http.StatusUnauthorized, "The sign-in was refused: "+q.Get("error_description"))
			failures <- fmt.Errorf("the sign-in was refused: %s %s", q.Get("error"), q.Get("error_description"))
		case q.Get("code") == "":
			answer(w, http.StatusBadRequest, "The sign-in answer holds no code.")
			failures <- errors.New("the sign-in answer holds no code")
		default:
			answer(w, http.StatusOK, "You are signed in. You can close this tab and go back to the terminal.")
			codes <- q.Get("code")
		}
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	fmt.Fprintf(b.Out, "Opening the sign-in page in your browser. If it does not open, go to:\n  %s\n", authURL)
	if b.Open != nil {
		_ = b.Open(authURL)
	}

	timeout := b.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-ctx.Done():
		return Credentials{}, fmt.Errorf("no sign-in after %s", timeout)
	case err := <-failures:
		return Credentials{}, err
	case code := <-codes:
		token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
		if err != nil {
			return Credentials{}, fmt.Errorf("the sign-in could not be completed: %w", err)
		}
		return credentialsFrom(profile, Credentials{}, token), nil
	}
}

func answer(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!DOCTYPE html><html><head><meta charset="utf-8"><title>rmia</title></head>`+
		`<body style="font:16px sans-serif;margin:48px"><p>%s</p></body></html>`, html.EscapeString(message))
}

func randomString() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
