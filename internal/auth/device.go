package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/oauth2"

	"github.com/cml-x/rmia-cli/internal/config"
)

// The audience scope makes Zitadel issue an access token the platform's API accepts, and the
// resource owner scope puts the user's organization in the ID token.
var scopes = []string{
	"openid", "profile", "email", "offline_access",
	"urn:zitadel:iam:org:project:id:zitadel:aud",
	"urn:zitadel:iam:user:resourceowner",
}

// DeviceLogin signs the user in with the device authorization flow: the CLI shows a code, the
// user approves it in a browser.
type DeviceLogin struct {
	HTTP *http.Client
	Out  io.Writer
}

func (d DeviceLogin) Login(ctx context.Context, profile config.Profile) (Credentials, error) {
	if profile.ClientID == "" {
		return Credentials{}, fmt.Errorf("no client id for %s: give --client-id", profile.Issuer)
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, d.HTTP)
	endpoints, err := discover(ctx, d.HTTP, profile.Issuer)
	if err != nil {
		return Credentials{}, err
	}
	if endpoints.DeviceAuthURL == "" {
		return Credentials{}, fmt.Errorf("%s offers no sign-in by code: sign in from a browser", profile.Issuer)
	}
	profile.TokenURL = endpoints.TokenURL
	cfg := oauth2Config(profile, endpoints)

	grant, err := cfg.DeviceAuth(ctx)
	if err != nil {
		return Credentials{}, fmt.Errorf("the sign-in could not start: %w", err)
	}
	link := config.FirstOf(grant.VerificationURIComplete, grant.VerificationURI)
	fmt.Fprintf(d.Out, "Open %s and confirm the code %s\n", link, grant.UserCode)

	token, err := cfg.DeviceAccessToken(ctx, grant)
	if err != nil {
		return Credentials{}, fmt.Errorf("the sign-in did not complete: %w", err)
	}
	return credentialsFrom(profile, Credentials{}, token), nil
}

func oauth2Config(profile config.Profile, endpoint oauth2.Endpoint) *oauth2.Config {
	// A native application has no secret: the client id goes in the body of each request.
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	return &oauth2.Config{ClientID: profile.ClientID, Endpoint: endpoint, Scopes: scopes}
}

func discover(ctx context.Context, client *http.Client, issuer string) (oauth2.Endpoint, error) {
	url := strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return oauth2.Endpoint{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return oauth2.Endpoint{}, fmt.Errorf("%s cannot be reached: %w", issuer, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oauth2.Endpoint{}, fmt.Errorf("%s answered %s to its discovery", issuer, resp.Status)
	}
	var doc struct {
		Auth   string `json:"authorization_endpoint"`
		Device string `json:"device_authorization_endpoint"`
		Token  string `json:"token_endpoint"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return oauth2.Endpoint{}, fmt.Errorf("the discovery of %s cannot be read: %w", issuer, err)
	}
	if doc.Token == "" {
		return oauth2.Endpoint{}, fmt.Errorf("the discovery of %s gives no token endpoint", issuer)
	}
	return oauth2.Endpoint{AuthURL: doc.Auth, DeviceAuthURL: doc.Device, TokenURL: doc.Token}, nil
}
