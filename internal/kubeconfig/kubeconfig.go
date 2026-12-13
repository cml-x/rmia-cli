// Package kubeconfig prepares the kubeconfig of a client cluster for the platform.
package kubeconfig

import (
	"errors"
	"fmt"
	"net"
	"net/url"

	"k8s.io/client-go/tools/clientcmd"
	api "k8s.io/client-go/tools/clientcmd/api"
)

// ForPlatform returns the kubeconfig of one cluster under the given name, with its server moved to
// endpoint (a host, or host:port) when one is given. k3s writes a server on 127.0.0.1, which the
// platform cannot reach: such a kubeconfig needs an endpoint.
func ForPlatform(raw []byte, name, endpoint string) ([]byte, error) {
	cfg, err := clientcmd.Load(raw)
	if err != nil {
		return nil, fmt.Errorf("the kubeconfig cannot be read: %w", err)
	}
	ctxName := cfg.CurrentContext
	if ctxName == "" && len(cfg.Contexts) == 1 {
		for n := range cfg.Contexts {
			ctxName = n
		}
	}
	current, ok := cfg.Contexts[ctxName]
	if !ok {
		return nil, errors.New("the kubeconfig has no current context")
	}
	cluster, ok := cfg.Clusters[current.Cluster]
	if !ok {
		return nil, fmt.Errorf("the kubeconfig has no cluster %q", current.Cluster)
	}
	user, ok := cfg.AuthInfos[current.AuthInfo]
	if !ok {
		return nil, fmt.Errorf("the kubeconfig has no user %q", current.AuthInfo)
	}

	server, err := serverAt(cluster.Server, endpoint)
	if err != nil {
		return nil, err
	}
	out := api.NewConfig()
	c := cluster.DeepCopy()
	c.Server = server
	out.Clusters[name] = c
	out.AuthInfos[name] = user.DeepCopy()
	out.Contexts[name] = &api.Context{Cluster: name, AuthInfo: name, Namespace: current.Namespace}
	out.CurrentContext = name
	if err := clientcmd.Validate(*out); err != nil {
		return nil, fmt.Errorf("the kubeconfig is not valid: %w", err)
	}
	return clientcmd.Write(*out)
}

func serverAt(server, endpoint string) (string, error) {
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("the server %q of the kubeconfig is not a URL", server)
	}
	if endpoint == "" {
		if isLoopback(u.Hostname()) {
			return "", fmt.Errorf("the kubeconfig points at %s, which the platform cannot reach: give --endpoint", u.Host)
		}
		return server, nil
	}
	if _, _, err := net.SplitHostPort(endpoint); err == nil {
		u.Host = endpoint
	} else if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(endpoint, port)
	} else {
		u.Host = endpoint
	}
	return u.String(), nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
