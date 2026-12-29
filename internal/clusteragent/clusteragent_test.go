package clusteragent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

var join = Join{
	Cluster:             "paris-1",
	RegistrationAddress: "join.example.com:443",
	CAData:              "Q0E=",
	Token:               "registration-token",
	AccountNamespace:    "kube-system",
	AccountName:         "kubevela-hub",
}

func objects(t *testing.T) (first, second []Object) {
	t.Helper()
	first, second, err := Objects(join)
	if err != nil {
		t.Fatal(err)
	}
	return first, second
}

func find(t *testing.T, objects []Object, kind, name string) Object {
	t.Helper()
	for _, o := range objects {
		if o.Kind() == kind && o.Name() == name {
			return o
		}
	}
	t.Fatalf("no %s %s", kind, name)
	return nil
}

func TestObjectsRegisterTheClusterUnderItsNameWithTheTokenOfItsJoin(t *testing.T) {
	first, second := objects(t)

	if len(second) != 1 || second[0].Kind() != "Klusterlet" {
		t.Fatalf("the second round is %v", second)
	}
	spec := second[0]["spec"].(map[string]any)
	if spec["clusterName"] != "paris-1" {
		t.Fatalf("clusterName %v", spec["clusterName"])
	}
	driver := spec["registrationConfiguration"].(map[string]any)["registrationDriver"].(map[string]any)
	if driver["authType"] != "grpc" {
		t.Fatalf("the agent does not register over gRPC: %v", driver)
	}

	secret := find(t, first, "Secret", "bootstrap-hub-kubeconfig")
	if secret.Namespace() != "open-cluster-management-agent" {
		t.Fatalf("namespace %s", secret.Namespace())
	}
	data := secret["stringData"].(map[string]any)
	registration := map[string]string{}
	if err := yaml.Unmarshal([]byte(data["config.yaml"].(string)), &registration); err != nil {
		t.Fatal(err)
	}
	if registration["url"] != "join.example.com:443" || registration["caData"] != "Q0E=" || registration["token"] != "registration-token" {
		t.Fatalf("registration %v", registration)
	}
	if strings.Contains(data["kubeconfig"].(string), "registration-token") {
		t.Fatal("the placeholder kubeconfig holds the token")
	}

	for _, kind := range []string{"CustomResourceDefinition", "Deployment"} {
		found := false
		for _, o := range first {
			found = found || o.Kind() == kind
		}
		if !found {
			t.Errorf("no %s in the first round", kind)
		}
	}
	find(t, first, "Namespace", "open-cluster-management")
	find(t, first, "Namespace", "open-cluster-management-agent")
}

func TestObjectsGiveThePlatformAnAccountOfTheCluster(t *testing.T) {
	first, _ := objects(t)
	account := find(t, first, "ServiceAccount", "kubevela-hub")
	if account.Namespace() != "kube-system" {
		t.Fatalf("namespace %s", account.Namespace())
	}
	binding := find(t, first, "ClusterRoleBinding", "kubevela-hub")
	subject := binding["subjects"].([]any)[0].(map[string]any)
	if binding["roleRef"].(map[string]any)["name"] != "cluster-admin" || subject["name"] != "kubevela-hub" || subject["namespace"] != "kube-system" {
		t.Fatalf("binding %v", binding)
	}
}

func TestObjectsNeedAllThePlatformGives(t *testing.T) {
	incomplete := join
	incomplete.Token = ""
	if _, _, err := Objects(incomplete); err == nil {
		t.Fatal("objects without a token")
	}
}

func TestEveryObjectHasAPlaceOnTheAPIServer(t *testing.T) {
	first, second := objects(t)
	for _, o := range append(first, second...) {
		if _, err := pathOf(o); err != nil {
			t.Error(err)
		}
	}
}

type call struct{ method, path, contentType, body string }

func apiServer(t *testing.T, answer func(c call) (int, string)) (Installer, *[]call) {
	t.Helper()
	calls := &[]call{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c := call{r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), string(body)}
		*calls = append(*calls, c)
		if r.Header.Get("Authorization") != "Bearer admin-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		status, text := answer(c)
		w.WriteHeader(status)
		io.WriteString(w, text)
	}))
	t.Cleanup(server.Close)
	authority := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- cluster: {server: "` + server.URL + `", certificate-authority-data: ` + authority + `}
  name: c
contexts:
- context: {cluster: c, user: u}
  name: c
current-context: c
users:
- name: u
  user: {token: admin-token}
`
	installer, err := WithKubeconfig([]byte(kubeconfig))
	if err != nil {
		t.Fatal(err)
	}
	return installer, calls
}

func TestInstallWithAKubeconfigAppliesEachObjectAndWaitsForTheDefinition(t *testing.T) {
	definitionRetry = time.Millisecond
	refused := 0
	installer, calls := apiServer(t, func(c call) (int, string) {
		if strings.Contains(c.path, "/klusterlets/") && refused < 2 {
			refused++
			return http.StatusNotFound, `{"message":"the server could not find the requested resource"}`
		}
		return http.StatusOK, `{}`
	})
	first, second := objects(t)

	if err := installer.Install(context.Background(), first, second); err != nil {
		t.Fatal(err)
	}

	if len(*calls) != len(first)+3 {
		t.Fatalf("%d calls for %d objects and two refusals", len(*calls), len(first)+1)
	}
	for _, c := range *calls {
		if c.method != http.MethodPatch || c.contentType != "application/apply-patch+yaml" || !strings.HasSuffix(c.path, "?fieldManager=rmia&force=true") {
			t.Fatalf("%s %s as %s", c.method, c.path, c.contentType)
		}
	}
	last := (*calls)[len(*calls)-1]
	if last.path != "/apis/operator.open-cluster-management.io/v1/klusterlets/klusterlet?fieldManager=rmia&force=true" {
		t.Fatalf("last call %s", last.path)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(last.body), &sent); err != nil || sent["kind"] != "Klusterlet" {
		t.Fatalf("body %s", last.body)
	}
}

func TestInstallWithAKubeconfigSaysWhichObjectTheClusterRefused(t *testing.T) {
	installer, _ := apiServer(t, func(c call) (int, string) {
		if strings.Contains(c.path, "/deployments/") {
			return http.StatusForbidden, `{"message":"deployments.apps is forbidden"}`
		}
		return http.StatusOK, `{}`
	})
	first, second := objects(t)
	err := installer.Install(context.Background(), first, second)
	if err == nil || !strings.Contains(err.Error(), "Deployment klusterlet") || !strings.Contains(err.Error(), "deployments.apps is forbidden") {
		t.Fatalf("got %v", err)
	}
}

func TestTokenWithAKubeconfig(t *testing.T) {
	installer, calls := apiServer(t, func(call) (int, string) {
		return http.StatusCreated, `{"status":{"token":"a.b.c"}}`
	})
	token, err := installer.Token(context.Background(), "kube-system", "kubevela-hub", 600)
	if err != nil || token != "a.b.c" {
		t.Fatalf("%q %v", token, err)
	}
	c := (*calls)[0]
	if c.method != http.MethodPost || c.path != "/api/v1/namespaces/kube-system/serviceaccounts/kubevela-hub/token" || !strings.Contains(c.body, `"expirationSeconds":600`) {
		t.Fatalf("%s %s %s", c.method, c.path, c.body)
	}
}

type scriptedRunner struct {
	commands []string
	stdin    []string
	answer   string
}

func (r *scriptedRunner) Run(_ context.Context, command string, stdin io.Reader) ([]byte, error) {
	r.commands = append(r.commands, command)
	text := ""
	if stdin != nil {
		raw, _ := io.ReadAll(stdin)
		text = string(raw)
	}
	r.stdin = append(r.stdin, text)
	return []byte(r.answer), nil
}

func TestInstallOverSSHAppliesInTwoRoundsAroundTheDefinition(t *testing.T) {
	runner := &scriptedRunner{}
	first, second := objects(t)

	if err := OverSSH(runner).Install(context.Background(), first, second); err != nil {
		t.Fatal(err)
	}

	if len(runner.commands) != 3 {
		t.Fatalf("commands %v", runner.commands)
	}
	apply := "k3s kubectl apply --server-side --force-conflicts --field-manager=rmia -f -"
	if runner.commands[0] != apply || runner.commands[2] != apply {
		t.Fatalf("commands %v", runner.commands)
	}
	if runner.commands[1] != "k3s kubectl wait --for=condition=Established --timeout=60s crd/klusterlets.operator.open-cluster-management.io" {
		t.Fatalf("wait %s", runner.commands[1])
	}
	if strings.Contains(runner.stdin[0], "\nkind: Klusterlet\n") || !strings.Contains(runner.stdin[2], "\nkind: Klusterlet\n") {
		t.Fatal("the klusterlet goes in the second round only")
	}
	if strings.Count(runner.stdin[0], "\n---\n") != len(first)-1 {
		t.Fatalf("%d documents for %d objects", strings.Count(runner.stdin[0], "\n---\n")+1, len(first))
	}
	for _, command := range runner.commands {
		if strings.Contains(command, "registration-token") {
			t.Fatal("the token of the join is on a command line")
		}
	}
}

func TestTokenOverSSH(t *testing.T) {
	runner := &scriptedRunner{answer: "a.b.c\n"}
	token, err := OverSSH(runner).Token(context.Background(), "kube-system", "kubevela-hub", 600)
	if err != nil || token != "a.b.c" {
		t.Fatalf("%q %v", token, err)
	}
	if runner.commands[0] != "k3s kubectl create token 'kubevela-hub' -n 'kube-system' --duration=600s" {
		t.Fatalf("command %s", runner.commands[0])
	}
	runner.answer = "error: failed to create token\n"
	if _, err := OverSSH(runner).Token(context.Background(), "kube-system", "kubevela-hub", 600); err == nil {
		t.Fatal("an answer that is no token passed")
	}
}
