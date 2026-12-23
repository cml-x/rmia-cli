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
	// ClientID is the client this server is for the sign-in service, registered there with the
	// return address <PublicURL>/callback. With it, the applications of the agents register and
	// sign in here; without it, they are sent to the sign-in service, which must know each one.
	ClientID string
	// Key seals what the server hands out during a sign-in: 32 bytes, the same on every
	// instance. Needed with ClientID.
	Key []byte
	// HTTP makes the calls to the platform; when nil, a client with a timeout of 60 seconds that
	// keeps its connections to the platform open.
	HTTP *http.Client
	// MaxAtOnce is how many calls of agents are served together, 1024 when zero. One over is
	// answered 503 with the time to wait.
	MaxAtOnce int
	// MaxBody is the size in bytes a call of an agent may have, 8 MiB when zero.
	MaxBody int64
}

const (
	// Path is where the MCP endpoint is served. Every other address of the server is under it,
	// so that the server shares a host with other applications, which route Path to it.
	Path = "/mcp"
	// The metadata are found from the root of the host, with the path of what they describe
	// after them (RFC 9728, RFC 8414), and under Path for an application that looks there.
	wellKnown     = "/.well-known/"
	metadataName  = "oauth-protected-resource"
	metadataPath  = wellKnown + metadataName + Path
	healthPath    = Path + "/healthz"
	iconPath      = Path + "/icon.svg"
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
		cfg.HTTP = platformClient()
	}
	cfg.HTTP = carrying(cfg.HTTP)
	read, cancel := context.WithTimeout(ctx, settingsReads)
	defer cancel()
	settings, err := platform.Settings(read, cfg.HTTP, cfg.PlatformURL)
	if err != nil {
		return nil, err
	}
	h := &handler{cfg: cfg, settings: settings}
	service := &signIn{issuer: settings.Issuer, http: cfg.HTTP}
	h.users = &userinfo{signIn: service, verified: map[[32]byte]verifiedToken{}}

	mux := http.NewServeMux()
	// Where an application signs in: here when the server has its client, else the sign-in service.
	authorizationServer := settings.Issuer
	if cfg.ClientID != "" {
		seals, err := newSealer(cfg.Key)
		if err != nil {
			return nil, err
		}
		authorizationServer = public + Path
		(&broker{public: public, clientID: cfg.ClientID, scopes: settings.Scopes, signIn: service, seals: seals}).routes(mux)
	}

	metadata := mcpauth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               public + Path,
		AuthorizationServers:   []string{authorizationServer},
		ScopesSupported:        settings.Scopes,
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "RMIA Platform",
	})
	// One server for every caller: its tools are read once, and a call runs for who sent it.
	server, err := cli.NewSharedMCPServer(cfg.Version, selectionOf, h.depsOf)
	if err != nil {
		return nil, err
	}
	server.AddReceivingMiddleware(toolsObserved(), observingLimited(newQuota(observingPerMinute)))
	endpoint := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	signedIn := mcpauth.RequireBearerToken(h.users.verify, &mcpauth.RequireBearerTokenOptions{
		ResourceMetadataURL:    public + metadataPath,
		AllowMissingExpiration: true,
	})

	welcome := home(public+Path, strings.TrimRight(cfg.PlatformURL, "/"))
	served := selecting(bounded(signedIn(endpoint), cfg.MaxAtOnce, cfg.MaxBody))
	mux.Handle(metadataPath, metadata)
	mux.Handle(Path+wellKnown+metadataName, metadata)
	// A person who opens the address of the endpoint in a browser reads what it is for.
	mux.HandleFunc(Path, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.Header.Get("Authorization") == "" && strings.Contains(r.Header.Get("Accept"), "text/html") {
			welcome(w, r)
			return
		}
		served.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /{$}", welcome)
	mux.HandleFunc("GET "+iconPath, showIcon)
	mux.HandleFunc(healthPath, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok\n")
	})
	return observed(mux), nil
}

type handler struct {
	cfg      Config
	settings config.Settings
	users    *userinfo
}

// depsOf gives the commands of one call the session of its caller: the token the request came
// with, and what the sign-in service said of it.
func (h *handler) depsOf(_ context.Context, req *mcp.CallToolRequest) (cli.Deps, error) {
	extra := req.GetExtra()
	if extra == nil || extra.TokenInfo == nil {
		return cli.Deps{}, errNotSignedIn
	}
	token := bearerOf(extra.Header)
	if token == "" {
		return cli.Deps{}, errNotSignedIn
	}
	claims, _ := extra.TokenInfo.Extra[claimsKey].(map[string]any)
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
	return cli.Deps{
		Out:           io.Discard,
		Err:           io.Discard,
		Version:       h.cfg.Version,
		Credentials:   session,
		Context:       contextOf{session},
		Clusters:      func() (cli.ClusterRegistry, error) { return api, nil },
		Addons:        func() (cli.AddonSwitch, error) { return api, nil },
		BusinessUnits: func() (cli.BusinessUnitLister, error) { return signIn, nil },
		API:           func() (cli.PlatformAPI, error) { return api, nil },
	}, nil
}

var errNotSignedIn = errors.New("the call carries no token: sign in again in your application")

func bearer(r *http.Request) string { return bearerOf(r.Header) }

func bearerOf(header http.Header) string {
	scheme, token, found := strings.Cut(header.Get("Authorization"), " ")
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

// Update gives a command the context as its change leaves it, for the call it runs in: a
// business unit created is one the call acts in, and the next call names it.
func (s contextOf) Update(_ context.Context, change func(*config.Context)) (config.Context, error) {
	c := s.c.context
	change(&c)
	return c, nil
}

func (s contextOf) Save(config.Context) error {
	return errors.New("the context of a hosted call is not kept: give business_unit and env on each call")
}
