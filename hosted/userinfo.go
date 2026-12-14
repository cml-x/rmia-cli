package hosted

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
)

const claimsKey = "claims"

// userinfo checks an access token by asking the sign-in service who it belongs to. A token it
// knows is trusted for a minute, so that the calls of one conversation ask once.
type userinfo struct {
	issuer string
	http   *http.Client

	mu       sync.Mutex
	endpoint string
	verified map[[32]byte]verifiedToken
}

type verifiedToken struct {
	info  *mcpauth.TokenInfo
	until time.Time
}

func (u *userinfo) verify(ctx context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
	key := sha256.Sum256([]byte(token))
	now := time.Now()
	u.mu.Lock()
	known, ok := u.verified[key]
	u.mu.Unlock()
	if ok && now.Before(known.until) {
		return known.info, nil
	}
	endpoint, err := u.userinfoEndpoint(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := u.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the sign-in service cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, mcpauth.ErrInvalidToken
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("the sign-in service answered %d", resp.StatusCode)
	}
	claims := map[string]any{}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&claims); err != nil {
		return nil, fmt.Errorf("the answer of the sign-in service cannot be read: %w", err)
	}
	subject, _ := claims["sub"].(string)
	if subject == "" {
		return nil, mcpauth.ErrInvalidToken
	}
	info := &mcpauth.TokenInfo{UserID: subject, Extra: map[string]any{claimsKey: claims}}
	u.mu.Lock()
	for other, v := range u.verified {
		if now.After(v.until) {
			delete(u.verified, other)
		}
	}
	u.verified[key] = verifiedToken{info: info, until: now.Add(verifiedFor)}
	u.mu.Unlock()
	return info, nil
}

// userinfoEndpoint reads once where the sign-in service answers who a token belongs to.
func (u *userinfo) userinfoEndpoint(ctx context.Context) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.endpoint != "" {
		return u.endpoint, nil
	}
	address := strings.TrimRight(u.issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", err
	}
	resp, err := u.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("the sign-in service cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	var configuration struct {
		Userinfo string `json:"userinfo_endpoint"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&configuration) != nil || configuration.Userinfo == "" {
		return "", fmt.Errorf("%s does not say where it answers who a token belongs to", u.issuer)
	}
	u.endpoint = configuration.Userinfo
	return u.endpoint, nil
}
