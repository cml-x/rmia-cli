package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/cml-x/rmia-cli/internal/filestore"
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
	// BusinessUnits are those of the organization, as the last login, set-bu or bu list read them.
	BusinessUnits []Named `json:"businessUnits,omitempty"`
	// Environment is the one of rmia set-env: its name (ID), which the API takes, and its alias.
	Environment *Named `json:"environment,omitempty"`
	// RemoteServers are the servers the commands of rmia remote reached from this machine;
	// RemoteServer is the host of the one they reach when --host is not given.
	RemoteServers []RemoteServer `json:"remoteServers,omitempty"`
	RemoteServer  string         `json:"remoteServer,omitempty"`
	// Addons are the command-line tools of rmia addon enable, whose commands rmia passes on.
	Addons []Addon `json:"addons,omitempty"`
}

// Addon is a command-line tool enabled with rmia addon enable, and the program rmia runs for it.
type Addon struct {
	Name    string `json:"name"`
	Program string `json:"program"`
}

// AddonOf is the addon enabled under that name.
func (c Context) AddonOf(name string) (Addon, bool) {
	for _, a := range c.Addons {
		if a.Name == name {
			return a, true
		}
	}
	return Addon{}, false
}

// RemoteServer is a server reached over SSH: how to reach it and what rmia installed on it.
type RemoteServer struct {
	Host       string `json:"host"`
	User       string `json:"user"`
	SSHKey     string `json:"sshKey,omitempty"`
	KnownHosts string `json:"knownHosts,omitempty"`
	Role       string `json:"role,omitempty"`
}

// RecordRemoteServer adds the server, or replaces the one of the same host.
func (c *Context) RecordRemoteServer(r RemoteServer) {
	for i, known := range c.RemoteServers {
		if known.Host == r.Host {
			if r.Role == "" {
				r.Role = known.Role
			}
			c.RemoteServers[i] = r
			return
		}
	}
	c.RemoteServers = append(c.RemoteServers, r)
}

// RemoteServerOf is the server recorded for a host.
func (c Context) RemoteServerOf(host string) (RemoteServer, bool) {
	for _, r := range c.RemoteServers {
		if host != "" && r.Host == host {
			return r, true
		}
	}
	return RemoteServer{}, false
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
	data, err := filestore.Read(f.Path)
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

// Save writes the file whole, through a temporary file of its own.
func (f ContextFile) Save(c Context) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return filestore.Write(f.Path, append(data, '\n'), 0o644)
}

// Update applies change to the file as it is now, under a lock: another rmia writing at the same
// time waits, and neither loses what the other wrote.
func (f ContextFile) Update(ctx context.Context, change func(*Context)) (Context, error) {
	unlock, err := filestore.Lock(ctx, f.Path)
	if err != nil {
		return Context{}, err
	}
	defer unlock()
	c, err := f.Load()
	if err != nil {
		return Context{}, err
	}
	change(&c)
	return c, f.Save(c)
}
