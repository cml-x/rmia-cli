package platform

import (
	"context"
	"net/http"
)

// ClusterRequest registers a cluster for a business unit, or for a whole organization when
// BusinessUnit is empty. The platform sets the labels from what it checks of the user.
type ClusterRequest struct {
	Name         string `json:"name"`
	Alias        string `json:"alias,omitempty"`
	Description  string `json:"description,omitempty"`
	KubeConfig   string `json:"kubeConfig"`
	Org          string `json:"org,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Region       string `json:"region,omitempty"`
	BusinessUnit string `json:"-"`
}

type Cluster struct {
	Name         string            `json:"name"`
	Alias        string            `json:"alias,omitempty"`
	APIServerURL string            `json:"apiServerURL,omitempty"`
	Status       string            `json:"status,omitempty"`
	Connection   string            `json:"connection,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	Base         *ClusterBase      `json:"base,omitempty"`
	VaultAccess  *VaultAccess      `json:"vaultAccess,omitempty"`
}

// ClusterBase is what the platform installs on a cluster so that environments can run there. State
// is none, installing, ready or failed; Elements gives the state of each element.
type ClusterBase struct {
	State       string            `json:"state"`
	Message     string            `json:"message,omitempty"`
	Connection  string            `json:"connection,omitempty"`
	Elements    map[string]string `json:"elements,omitempty"`
	VaultAccess *VaultAccess      `json:"vaultAccess,omitempty"`
}

// VaultAccess tells whether the environments of a cluster can read their configurations: ready,
// none, failed, or off on a platform without a vault.
type VaultAccess struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

func (c *Client) RegisterCluster(ctx context.Context, r ClusterRequest) (Cluster, error) {
	header := http.Header{}
	if r.BusinessUnit != "" {
		header.Set("x-business-unit-id", r.BusinessUnit)
	}
	var cluster Cluster
	err := c.do(ctx, http.MethodPost, "/cloud/v1/clusters", header, r, &cluster)
	return cluster, err
}
