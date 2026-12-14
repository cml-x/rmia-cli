package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/oauth2"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/page"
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

// loginWords are the texts of the page the browser shows when it comes back, each written for
// its language.
type loginWords struct {
	page.Language
	done, doneText, failed       string
	wrongAnswer, refused, noCode string
}

var (
	loginEnglish = loginWords{
		Language:    page.English,
		done:        "You are signed in",
		doneText:    "You can close this tab and go back to the terminal.",
		failed:      "The sign-in did not go through",
		wrongAnswer: "This answer does not belong to the sign-in under way. Run rmia login again.",
		refused:     "The sign-in was refused: %s",
		noCode:      "The sign-in answer holds no code. Run rmia login again.",
	}
	loginFrench = loginWords{
		Language:    page.French,
		done:        "Vous êtes connecté",
		doneText:    "Vous pouvez fermer cet onglet et revenir au terminal.",
		failed:      "La connexion n'a pas abouti",
		wrongAnswer: "Cette réponse ne correspond pas à la connexion en cours. Relancez rmia login.",
		refused:     "La connexion a été refusée : %s",
		noCode:      "La réponse de connexion ne contient aucun code. Relancez rmia login.",
	}
)

func loginWordsFor(r *http.Request) loginWords {
	if page.IsFrench(r) {
		return loginFrench
	}
	return loginEnglish
}

// answer shows the person, in the browser, how the sign-in ended.
func answer(w http.ResponseWriter, r *http.Request, status int, heading, text string) {
	p := loginWordsFor(r).Shell(r, heading, page.IconData)
	p.Text = []string{text}
	page.Show(w, status, p, "")
}

func (b BrowserLogin) Login(ctx context.Context, profile config.Profile) (Credentials, error) {
	if profile.ClientID == "" {
		return Credentials{}, errNotSetUp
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
		t := loginWordsFor(r)
		q := r.URL.Query()
		switch {
		case q.Get("state") != state:
			answer(w, r, http.StatusBadRequest, t.failed, t.wrongAnswer)
			failures <- errors.New("the sign-in answer does not match the request")
		case q.Get("error") != "":
			answer(w, r, http.StatusUnauthorized, t.failed, fmt.Sprintf(t.refused, q.Get("error_description")))
			failures <- fmt.Errorf("the sign-in was refused: %s %s", q.Get("error"), q.Get("error_description"))
		case q.Get("code") == "":
			answer(w, r, http.StatusBadRequest, t.failed, t.noCode)
			failures <- errors.New("the sign-in answer holds no code")
		default:
			answer(w, r, http.StatusOK, t.done, t.doneText)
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

func randomString() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
