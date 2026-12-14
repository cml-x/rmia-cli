package hosted

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// signIn is the sign-in service of the platform, with the addresses it publishes.
type signIn struct {
	issuer string
	http   *http.Client

	mu        sync.Mutex
	endpoints *endpoints
}

type endpoints struct {
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	Userinfo      string `json:"userinfo_endpoint"`
}

// discover reads once the addresses of the sign-in service.
func (s *signIn) discover(ctx context.Context) (*endpoints, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.endpoints != nil {
		return s.endpoints, nil
	}
	address := strings.TrimRight(s.issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the sign-in service cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	var found endpoints
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&found) != nil || found.Userinfo == "" {
		return nil, fmt.Errorf("%s does not publish its addresses", s.issuer)
	}
	s.endpoints = &found
	return s.endpoints, nil
}
