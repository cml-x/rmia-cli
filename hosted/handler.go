// Package hosted serves the MCP tools of rmia over HTTP, for the agents that cannot start a
// command on a machine. Each request carries the access token of its caller: it is checked with
// the sign-in service, then sent as it is to the API of the platform, which applies the rights
// of the user. Nothing is kept between two requests.
package hosted

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/cml-x/rmia-cli/internal/auth"
	"github.com/cml-x/rmia-cli/internal/cli"
	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/mcpserver"
	"github.com/cml-x/rmia-cli/internal/platform"
)

// Config says where the server is reached and which platform it serves.
type Config struct {
	// PublicURL is the address the agents reach the server at, such as https://mcp.rmia.io.
	PublicURL string
	// PlatformURL is the console of the region, such as https://platform.rmia.io. It gives the
	// sign-in service, the API and the scopes, as it does for the CLI.
	PlatformURL string
	Version     string
	// HTTP makes the calls to the platform; a client with a timeout of 60 seconds when nil.
	HTTP *http.Client
}

const (
	// Path is where the MCP endpoint is served.
	Path          = "/mcp"
	metadataPath  = "/.well-known/oauth-protected-resource"
	healthPath    = "/healthz"
	verifiedFor   = time.Minute
	settingsReads = 30 * time.Second
)

// NewHandler reads the settings of the platform and builds the handler of the server: the MCP
// endpoint, the metadata that tell an agent where to sign in, and a health check.
func NewHandler(ctx context.Context, cfg Config) (http.Handler, error) {
	public := strings.TrimRight(cfg.PublicURL, "/")
	if !strings.HasPrefix(public, "https://") && !strings.HasPrefix(public, "http://") {
		return nil, fmt.Errorf("the public address %q is not a URL", cfg.PublicURL)
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	read, cancel := context.WithTimeout(ctx, settingsReads)
	defer cancel()
	settings, err := platform.Settings(read, cfg.HTTP, cfg.PlatformURL)
	if err != nil {
		return nil, err
	}
	h := &handler{cfg: cfg, settings: settings}
	h.users = &userinfo{issuer: settings.Issuer, http: cfg.HTTP, verified: map[[32]byte]verifiedToken{}}

	metadata := mcpauth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               public + Path,
		AuthorizationServers:   []string{settings.Issuer},
		ScopesSupported:        settings.Scopes,
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "RMIA Platform",
	})
	endpoint := mcp.NewStreamableHTTPHandler(h.serverFor, &mcp.StreamableHTTPOptions{Stateless: true})
	signedIn := mcpauth.RequireBearerToken(h.users.verify, &mcpauth.RequireBearerTokenOptions{
		ResourceMetadataURL:    public + metadataPath,
		AllowMissingExpiration: true,
	})

	mux := http.NewServeMux()
	mux.Handle(metadataPath, metadata)
	mux.Handle(metadataPath+Path, metadata)
	mux.Handle(Path, signedIn(endpoint))
	mux.HandleFunc(healthPath, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok\n")
	})
	return mux, nil
}

type handler struct {
	cfg      Config
	settings config.Settings
	users    *userinfo
}

// serverFor builds the MCP server of one request, over the session of its caller.
func (h *handler) serverFor(r *http.Request) *mcp.Server {
	info := mcpauth.TokenInfoFromContext(r.Context())
	token := bearer(r)
	if info == nil || token == "" {
		return nil
	}
	claims, _ := info.Extra[claimsKey].(map[string]any)
	session := caller{
		creds: auth.Credentials{
			Profile:     config.Profile{Issuer: h.settings.Issuer, APIURL: h.settings.APIURL, Scopes: h.settings.Scopes},
			AccessToken: token,
			Claims:      claims,
		},
		context: config.Context{
			PlatformURL: h.cfg.PlatformURL,
			Issuer:      h.settings.Issuer,
			APIURL:      h.settings.APIURL,
			Scopes:      h.settings.Scopes,
			Org:         cli.OrganizationOf(claims),
		},
	}
	api := &platform.Client{BaseURL: h.settings.APIURL, HTTP: h.cfg.HTTP, Tokens: session}
	signIn := &platform.Client{BaseURL: h.settings.Issuer, HTTP: h.cfg.HTTP, Tokens: session}
	server, err := cli.NewMCPServer(cli.Deps{
		Out:           io.Discard,
		Err:           io.Discard,
		Version:       h.cfg.Version,
		Credentials:   session,
		Context:       contextOf{session},
		Clusters:      func() (cli.ClusterRegistry, error) { return api, nil },
		Addons:        func() (cli.AddonSwitch, error) { return api, nil },
		BusinessUnits: func() (cli.BusinessUnitLister, error) { return signIn, nil },
		API:           func() (cli.PlatformAPI, error) { return api, nil },
	}, mcpserver.Hosted)
	if err != nil {
		return nil
	}
	return server
}

func bearer(r *http.Request) string {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// caller is the session of one request: the token it came with, and a context that holds the
// organization of the user only. It is what the files of ~/.rmia are to the CLI.
type caller struct {
	creds   auth.Credentials
	context config.Context
}

func (c caller) AccessToken(context.Context) (string, error) { return c.creds.AccessToken, nil }

func (c caller) Load() (auth.Credentials, error) { return c.creds, nil }

func (c caller) Save(auth.Credentials) error {
	return errors.New("the session of a hosted call is not kept")
}

func (c caller) Delete() error { return errors.New("the session of a hosted call is not kept") }

// contextOf gives the context store of a caller; it has the methods of the credential store
// under the same names, so the two are told apart by type.
type contextOf struct{ c caller }

func (s contextOf) Load() (config.Context, error) { return s.c.context, nil }

func (s contextOf) Save(config.Context) error {
	return errors.New("the context of a hosted call is not kept: give business_unit and env on each call")
}
