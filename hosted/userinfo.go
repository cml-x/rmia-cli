package hosted

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/sync/singleflight"
)

const (
	claimsKey = "claims"
	// asksFor is how long a check with the sign-in service may take.
	asksFor = 30 * time.Second
)

// userinfo checks an access token by asking the sign-in service who it belongs to. A token it
// knows is trusted for a minute, so that the calls of one conversation ask once.
type userinfo struct {
	signIn *signIn

	mu       sync.Mutex
	verified map[[32]byte]verifiedToken
	// asking holds the checks under way, so that the calls an agent sends together ask once.
	asking singleflight.Group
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
	// The check outlives the call that started it: the others wait for its answer.
	asked := u.asking.DoChan(string(key[:]), func() (any, error) {
		return u.ask(context.WithoutCancel(ctx), token, key)
	})
	select {
	case answer := <-asked:
		info, _ := answer.Val.(*mcpauth.TokenInfo)
		return info, answer.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (u *userinfo) ask(ctx context.Context, token string, key [32]byte) (*mcpauth.TokenInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, asksFor)
	defer cancel()
	now := time.Now()
	found, err := u.signIn.discover(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, found.Userinfo, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := u.signIn.http.Do(req)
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
