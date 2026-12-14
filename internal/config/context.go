package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Named is an organization or a business unit: its id, which the platform checks, and its name,
// which people read.
type Named struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Context is ~/.rmia/config.json: the region the CLI talks to, then the organization of the
// signed-in user and the business unit chosen with rmia set-bu. It holds no secret; the tokens
// are in credentials.json.
type Context struct {
	Region       string   `json:"region,omitempty"`
	PlatformURL  string   `json:"platformUrl"`
	Issuer       string   `json:"issuer"`
	APIURL       string   `json:"apiUrl"`
	ClientID     string   `json:"clientId"`
	Scopes       []string `json:"scopes,omitempty"`
	Org          *Named   `json:"org,omitempty"`
	BusinessUnit *Named   `json:"businessUnit,omitempty"`
	// Environment is the one of rmia set-env: its name (ID), which the API takes, and its alias.
	Environment *Named `json:"environment,omitempty"`
}

const domain = "rmia.io"

// CallbackPort is the loopback port registered with the redirections of the CLI in Zitadel.
const CallbackPort = 53682

// Settings are what the platform of a region gives the CLI at <platform>/api/cli: where to sign
// in, as which client, with which scopes, and where its API is.
type Settings struct {
	Issuer   string   `json:"issuer"`
	ClientID string   `json:"clientId"`
	APIURL   string   `json:"apiUrl"`
	Scopes   []string `json:"scopes"`
}

// ForRegion is the platform of a region, https://<region>.platform.rmia.io, or platform.rmia.io
// without region. The rest of the context comes from that platform (With).
func ForRegion(region string) (Context, error) {
	region = strings.ToLower(strings.TrimSpace(region))
	prefix := ""
	if region != "" {
		if strings.ContainsAny(region, "./:") {
			return Context{}, fmt.Errorf("%q is not a region name", region)
		}
		prefix = region + "."
	}
	return Context{Region: region, PlatformURL: "https://" + prefix + "platform." + domain}, nil
}

// With is the context completed with the settings its platform gave.
func (c Context) With(s Settings) Context {
	c.Issuer, c.ClientID, c.APIURL, c.Scopes = s.Issuer, s.ClientID, s.APIURL, s.Scopes
	return c
}

// Complete tells whether the context has what signing in needs.
func (c Context) Complete() bool {
	return c.Issuer != "" && c.ClientID != "" && c.APIURL != "" && len(c.Scopes) > 0
}

// Profile is the part of the context that login needs.
func (c Context) Profile() Profile {
	return Profile{Issuer: c.Issuer, ClientID: c.ClientID, APIURL: c.APIURL, Scopes: c.Scopes}
}

// ContextFile keeps the context in one JSON file.
type ContextFile struct {
	Path string
}

// Load reads the file; without one, the context of the default region.
func (f ContextFile) Load() (Context, error) {
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return ForRegion("")
	}
	if err != nil {
		return Context{}, err
	}
	var c Context
	if err := json.Unmarshal(data, &c); err != nil {
		return Context{}, fmt.Errorf("%s cannot be read: %w", f.Path, err)
	}
	return c, nil
}

func (f ContextFile) Save(c Context) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}
