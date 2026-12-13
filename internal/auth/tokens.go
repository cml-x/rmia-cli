package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// CredentialStore is where the tokens are kept between two commands.
type CredentialStore interface {
	Load() (Credentials, error)
	Save(Credentials) error
}

// StoredTokens gives the stored access token, refreshed and saved again once it has expired.
type StoredTokens struct {
	Store CredentialStore
	HTTP  *http.Client
	Now   func() time.Time
}

// A token this close to its expiry is refreshed, so that it does not expire on its way.
const expiryMargin = 30 * time.Second

func (s StoredTokens) AccessToken(ctx context.Context) (string, error) {
	creds, err := s.Store.Load()
	if err != nil {
		return "", err
	}
	if s.now().Add(expiryMargin).Before(creds.Expiry) {
		return creds.AccessToken, nil
	}
	if creds.RefreshToken == "" || creds.Profile.TokenURL == "" {
		return "", errors.New("the session has expired: run rmia login")
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, s.HTTP)
	cfg := oauth2Config(creds.Profile, oauth2.Endpoint{TokenURL: creds.Profile.TokenURL})
	expired := creds.token()
	expired.Expiry = time.Unix(1, 0)
	fresh, err := cfg.TokenSource(ctx, expired).Token()
	if err != nil {
		return "", fmt.Errorf("the session could not be renewed, run rmia login: %w", err)
	}
	creds = credentialsFrom(creds.Profile, creds, fresh)
	if err := s.Store.Save(creds); err != nil {
		return "", err
	}
	return creds.AccessToken, nil
}

func (s StoredTokens) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Claims reads the claims of a JWT without checking its signature. It serves display only:
// the platform checks every token it receives.
func Claims(jwt string) (map[string]any, error) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return nil, errors.New("the token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	claims := map[string]any{}
	return claims, json.Unmarshal(payload, &claims)
}
