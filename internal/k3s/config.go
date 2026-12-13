// Package k3s installs k3s on a host through a remote.Runner.
package k3s

import "sigs.k8s.io/yaml"

const (
	ConfigPath     = "/etc/rancher/k3s/config.yaml"
	KubeconfigPath = "/etc/rancher/k3s/k3s.yaml"
	scriptURL      = "https://get.k3s.io"
	scriptPath     = "/var/tmp/rmia-k3s-install.sh"
)

// ServerOptions are the settings of a k3s server that the CLI writes in its config.yaml.
type ServerOptions struct {
	TLSSANs    []string
	Traefik    bool
	ServiceLB  bool
	NodeLabels []string
}

type serverConfig struct {
	TLSSAN    []string `json:"tls-san,omitempty"`
	Disable   []string `json:"disable,omitempty"`
	NodeLabel []string `json:"node-label,omitempty"`
}

// ConfigYAML is the config.yaml of the server. Traefik stays off unless asked for, so that the
// gateways of the platform take ports 80 and 443.
func (o ServerOptions) ConfigYAML() ([]byte, error) {
	c := serverConfig{TLSSAN: o.TLSSANs, NodeLabel: o.NodeLabels}
	if !o.Traefik {
		c.Disable = append(c.Disable, "traefik")
	}
	if !o.ServiceLB {
		c.Disable = append(c.Disable, "servicelb")
	}
	return yaml.Marshal(c)
}
