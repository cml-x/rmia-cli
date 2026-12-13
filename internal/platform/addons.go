package platform

import (
	"context"
	"net/http"
	"net/url"
)

// AddonRequest turns an addon on or off for one cluster of a business unit, or of an organization
// when BusinessUnit is empty.
type AddonRequest struct {
	Addon        string
	Cluster      string
	Enabled      bool
	Org          string
	BusinessUnit string
}

type AddonState struct {
	Addon   string `json:"addon"`
	Cluster string `json:"cluster"`
	Enabled bool   `json:"enabled"`
	Changed bool   `json:"changed"`
}

func (c *Client) SetClusterAddon(ctx context.Context, r AddonRequest) (AddonState, error) {
	action := "disable"
	if r.Enabled {
		action = "enable"
	}
	header := http.Header{}
	if r.BusinessUnit != "" {
		header.Set("x-business-unit-id", r.BusinessUnit)
	}
	body := map[string]string{}
	if r.Org != "" {
		body["org"] = r.Org
	}
	path := "/cloud/v1/clusters/" + url.PathEscape(r.Cluster) + "/addons/" + url.PathEscape(r.Addon) + "/" + action
	var state AddonState
	err := c.do(ctx, http.MethodPost, path, header, body, &state)
	return state, err
}
