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
	Region       string `json:"region,omitempty"`
	PlatformURL  string `json:"platformUrl"`
	Issuer       string `json:"issuer"`
	APIURL       string `json:"apiUrl"`
	ClientID     string `json:"clientId"`
	Org          *Named `json:"org,omitempty"`
	BusinessUnit *Named `json:"businessUnit,omitempty"`
}

// The client id of the CLI in the Zitadel of each region. The default region has the empty name.
var Regions = map[string]string{
	"": "402182236742353178",
}

const domain = "rmia.io"

// CallbackPort is the loopback port registered with the redirections of the CLI in Zitadel.
const CallbackPort = 53682

// ForRegion is the context of a region: https://<region>.platform.rmia.io, its sign-in service at
// <region>.auth and its API at <region>.api. Without region, platform.rmia.io. A region whose
// client id is not known needs one.
func ForRegion(region, clientID string) (Context, error) {
	region = strings.ToLower(strings.TrimSpace(region))
	prefix := ""
	if region != "" {
		if strings.ContainsAny(region, "./:") {
			return Context{}, fmt.Errorf("%q is not a region name", region)
		}
		prefix = region + "."
	}
	id := FirstOf(clientID, Regions[region])
	if id == "" {
		return Context{}, fmt.Errorf("the client id of the region %s is not known: give --client-id", region)
	}
	return Context{
		Region:      region,
		PlatformURL: "https://" + prefix + "platform." + domain,
		Issuer:      "https://" + prefix + "auth." + domain,
		APIURL:      "https://" + prefix + "api." + domain,
		ClientID:    id,
	}, nil
}

// Profile is the part of the context that login needs.
func (c Context) Profile() Profile {
	return Profile{Issuer: c.Issuer, ClientID: c.ClientID, APIURL: c.APIURL}
}

// ContextFile keeps the context in one JSON file.
type ContextFile struct {
	Path string
}

// Load reads the file; without one, the context of the default region.
func (f ContextFile) Load() (Context, error) {
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return ForRegion("", "")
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
