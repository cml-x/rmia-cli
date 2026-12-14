package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cml-x/rmia-cli/internal/config"
)

// Settings reads what the platform of a region gives the CLI, at <platform>/api/cli. Nobody is
// signed in yet: the request carries no token.
func Settings(ctx context.Context, client *http.Client, platformURL string) (config.Settings, error) {
	url := strings.TrimRight(platformURL, "/") + "/api/cli"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return config.Settings{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return config.Settings{}, fmt.Errorf("%s cannot be reached: %w", platformURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return config.Settings{}, fmt.Errorf("%s gives no settings for the CLI (%d %s)", platformURL, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var s config.Settings
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return config.Settings{}, fmt.Errorf("the settings of %s cannot be read: %w", platformURL, err)
	}
	if s.Issuer == "" || s.ClientID == "" || s.APIURL == "" || len(s.Scopes) == 0 {
		return config.Settings{}, fmt.Errorf("the settings of %s are incomplete", platformURL)
	}
	return s, nil
}
