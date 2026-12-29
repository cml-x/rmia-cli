package clusteragent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/cml-x/rmia-cli/internal/remote"
)

// Installer acts on the cluster that joins.
type Installer interface {
	// Install applies the first round, waits for its definitions, then applies the second.
	Install(ctx context.Context, first, second []Object) error
	// Token makes a token of a service account of the cluster.
	Token(ctx context.Context, namespace, name string, seconds int) (string, error)
}

const fieldManager = "rmia"

// definitionWait is how long the cluster is given to know a definition just applied.
var definitionWait = 60 * time.Second

// OverSSH acts with the kubectl of a k3s server: nothing of the cluster leaves the server.
func OverSSH(r remote.Runner) Installer { return sshInstaller{r} }

type sshInstaller struct{ r remote.Runner }

func (s sshInstaller) apply(ctx context.Context, objects []Object) error {
	doc, err := YAML(objects)
	if err != nil {
		return err
	}
	_, err = s.r.Run(ctx, "k3s kubectl apply --server-side --force-conflicts --field-manager="+fieldManager+" -f -", bytes.NewReader(doc))
	return err
}

func (s sshInstaller) Install(ctx context.Context, first, second []Object) error {
	if err := s.apply(ctx, first); err != nil {
		return err
	}
	wait := fmt.Sprintf("k3s kubectl wait --for=condition=Established --timeout=%ds crd/%s", int(definitionWait.Seconds()), Definition)
	if _, err := s.r.Run(ctx, wait, nil); err != nil {
		return err
	}
	return s.apply(ctx, second)
}

func (s sshInstaller) Token(ctx context.Context, namespace, name string, seconds int) (string, error) {
	out, err := s.r.Run(ctx, fmt.Sprintf("k3s kubectl create token %s -n %s --duration=%ds", remote.Quote(name), remote.Quote(namespace), seconds), nil)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(out))
	if strings.Count(token, ".") != 2 || strings.ContainsAny(token, " \n") {
		return "", errors.New("the cluster gave no token for the account of the platform")
	}
	return token, nil
}

// WithKubeconfig acts on the API server of the cluster with a kubeconfig read on this machine.
// The kubeconfig is sent nowhere.
func WithKubeconfig(raw []byte) (Installer, error) {
	cfg, err := clientcmd.RESTConfigFromKubeConfig(raw)
	if err != nil {
		return nil, fmt.Errorf("the kubeconfig cannot be read: %w", err)
	}
	client, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, fmt.Errorf("the kubeconfig cannot be used: %w", err)
	}
	return &apiInstaller{base: strings.TrimRight(cfg.Host, "/"), client: client}, nil
}

type apiInstaller struct {
	base   string
	client *http.Client
}

// collections gives where each kind the agent needs is applied.
var collections = map[string]struct {
	prefix, plural string
	namespaced     bool
}{
	"CustomResourceDefinition": {"/apis/apiextensions.k8s.io/v1", "customresourcedefinitions", false},
	"Namespace":                {"/api/v1", "namespaces", false},
	"ServiceAccount":           {"/api/v1", "serviceaccounts", true},
	"Secret":                   {"/api/v1", "secrets", true},
	"ClusterRole":              {"/apis/rbac.authorization.k8s.io/v1", "clusterroles", false},
	"ClusterRoleBinding":       {"/apis/rbac.authorization.k8s.io/v1", "clusterrolebindings", false},
	"Deployment":               {"/apis/apps/v1", "deployments", true},
	"Klusterlet":               {"/apis/operator.open-cluster-management.io/v1", "klusterlets", false},
}

func pathOf(o Object) (string, error) {
	c, ok := collections[o.Kind()]
	if !ok {
		return "", fmt.Errorf("rmia does not know where to apply a %s", o.Kind())
	}
	path := c.prefix
	if c.namespaced {
		path += "/namespaces/" + url.PathEscape(o.Namespace())
	}
	return path + "/" + c.plural + "/" + url.PathEscape(o.Name()), nil
}

type statusError struct {
	status  int
	message string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("the cluster answered %d: %s", e.status, e.message)
}

func (a *apiInstaller) do(ctx context.Context, method, path, contentType string, in any, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("the cluster cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		status := struct {
			Message string `json:"message"`
		}{}
		_ = json.Unmarshal(data, &status)
		if status.Message == "" {
			status.Message = http.StatusText(resp.StatusCode)
		}
		return &statusError{status: resp.StatusCode, message: status.Message}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (a *apiInstaller) apply(ctx context.Context, o Object) error {
	path, err := pathOf(o)
	if err != nil {
		return err
	}
	return a.do(ctx, http.MethodPatch, path+"?fieldManager="+fieldManager+"&force=true", "application/apply-patch+yaml", o, nil)
}

func (a *apiInstaller) Install(ctx context.Context, first, second []Object) error {
	for _, o := range first {
		if err := a.apply(ctx, o); err != nil {
			return fmt.Errorf("%s %s: %w", o.Kind(), o.Name(), err)
		}
	}
	deadline := time.Now().Add(definitionWait)
	for _, o := range second {
		for {
			err := a.apply(ctx, o)
			if err == nil {
				break
			}
			// Until the cluster knows the definition, it answers that the kind does not exist.
			var status *statusError
			if !errors.As(err, &status) || status.status != http.StatusNotFound || time.Now().After(deadline) {
				return fmt.Errorf("%s %s: %w", o.Kind(), o.Name(), err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(definitionRetry):
			}
		}
	}
	return nil
}

var definitionRetry = 2 * time.Second

func (a *apiInstaller) Token(ctx context.Context, namespace, name string, seconds int) (string, error) {
	request := map[string]any{"apiVersion": "authentication.k8s.io/v1", "kind": "TokenRequest", "spec": map[string]any{"expirationSeconds": seconds}}
	answer := struct {
		Status struct {
			Token string `json:"token"`
		} `json:"status"`
	}{}
	path := fmt.Sprintf("/api/v1/namespaces/%s/serviceaccounts/%s/token", url.PathEscape(namespace), url.PathEscape(name))
	if err := a.do(ctx, http.MethodPost, path, "application/json", request, &answer); err != nil {
		return "", err
	}
	if answer.Status.Token == "" {
		return "", errors.New("the cluster gave no token for the account of the platform")
	}
	return answer.Status.Token, nil
}
