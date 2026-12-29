// Package clusteragent prepares and installs what a cluster needs to join the platform by itself:
// the agent that registers it and opens its tunnel, and the account the platform acts with.
package clusteragent

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"sigs.k8s.io/yaml"
)

// AgentVersion is the version of the agent the manifests below install.
const AgentVersion = "1.4.0"

// The klusterlet chart of Open Cluster Management, rendered without its bootstrap secret.
//
//go:embed klusterlet.yaml
var klusterletYAML string

const (
	agentNamespace    = "open-cluster-management-agent"
	operatorNamespace = "open-cluster-management"
	bootstrapSecret   = "bootstrap-hub-kubeconfig"
)

// Join is what the platform gives a cluster to register with.
type Join struct {
	Cluster string
	// RegistrationAddress is host:port; CAData, the authority of the registration, PEM in base64.
	RegistrationAddress, CAData, Token string
	// AccountNamespace and AccountName name the account the cluster makes for the platform.
	AccountNamespace, AccountName string
}

// Object is one Kubernetes object.
type Object map[string]any

func (o Object) Kind() string { s, _ := o["kind"].(string); return s }

func (o Object) meta(key string) string {
	m, _ := o["metadata"].(map[string]any)
	s, _ := m[key].(string)
	return s
}

func (o Object) Name() string      { return o.meta("name") }
func (o Object) Namespace() string { return o.meta("namespace") }

func object(apiVersion, kind, namespace, name string, rest map[string]any) Object {
	meta := map[string]any{"name": name}
	if namespace != "" {
		meta["namespace"] = namespace
	}
	o := Object{"apiVersion": apiVersion, "kind": kind, "metadata": meta}
	for k, v := range rest {
		o[k] = v
	}
	return o
}

// Objects returns what to apply on the cluster, in two rounds: the second holds what needs the
// definitions of the first to be known to the cluster.
func Objects(j Join) (first, second []Object, err error) {
	for _, value := range []string{j.Cluster, j.RegistrationAddress, j.CAData, j.Token, j.AccountNamespace, j.AccountName} {
		if value == "" {
			return nil, nil, errors.New("the platform did not give all a cluster needs to join")
		}
	}
	registration, err := yaml.Marshal(map[string]string{"url": j.RegistrationAddress, "caData": j.CAData, "token": j.Token})
	if err != nil {
		return nil, nil, err
	}
	// The agent wants a kubeconfig beside the settings of the registration; it calls nothing with it.
	placeholder, err := yaml.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Config", "current-context": "bootstrap",
		"clusters": []any{map[string]any{"name": "hub", "cluster": map[string]any{"server": "https://" + j.RegistrationAddress}}},
		"contexts": []any{map[string]any{"name": "bootstrap", "context": map[string]any{"cluster": "hub", "user": "bootstrap"}}},
		"users":    []any{map[string]any{"name": "bootstrap", "user": map[string]any{}}},
	})
	if err != nil {
		return nil, nil, err
	}

	first = []Object{object("v1", "Namespace", "", operatorNamespace, nil)}
	for _, doc := range strings.Split(klusterletYAML, "\n---\n") {
		o := Object{}
		if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
			return nil, nil, fmt.Errorf("the manifests of the agent cannot be read: %w", err)
		}
		if o.Kind() != "Klusterlet" {
			first = append(first, o)
			continue
		}
		spec, _ := o["spec"].(map[string]any)
		spec["clusterName"] = j.Cluster
		second = append(second, o)
	}
	if len(second) != 1 {
		return nil, nil, errors.New("the manifests of the agent hold no klusterlet")
	}
	first = append(first,
		object("v1", "Secret", agentNamespace, bootstrapSecret, map[string]any{
			"type":       "Opaque",
			"stringData": map[string]any{"kubeconfig": string(placeholder), "config.yaml": string(registration)},
		}),
		object("v1", "ServiceAccount", j.AccountNamespace, j.AccountName, nil),
		object("rbac.authorization.k8s.io/v1", "ClusterRoleBinding", "", j.AccountName, map[string]any{
			"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "cluster-admin"},
			"subjects": []any{map[string]any{"kind": "ServiceAccount", "namespace": j.AccountNamespace, "name": j.AccountName}},
		}),
	)
	return first, second, nil
}

// Definition is the definition the second round waits for.
const Definition = "klusterlets.operator.open-cluster-management.io"

// YAML writes objects as one stream of documents.
func YAML(objects []Object) ([]byte, error) {
	var out []byte
	for i, o := range objects {
		doc, err := yaml.Marshal(o)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			out = append(out, "---\n"...)
		}
		out = append(out, doc...)
	}
	return out, nil
}
