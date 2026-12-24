package cli

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ordersRepo = "GET /assets/v1/repositories/bu-1/orders"

func ordersAPI(extra map[string]string) *fakeAPI {
	answers := map[string]string{
		ordersRepo: `{"data":{"name":"orders","default_branch":"main"}}`,
		"GET /assets/v1/bu-1/repositories/orders/contents?ref=main": `{"data":[
			{"name":"src","path":"src","type":"dir"},{"name":"pom.xml","path":"pom.xml","sha":"p0m","type":"file"}]}`,
		"GET /assets/v1/bu-1/repositories/orders/contents/src?ref=main":          `{"data":[{"name":"a.yaml","path":"src/a.yaml","sha":"aaa","type":"file"}]}`,
		"GET /assets/v1/bu-1/repositories/orders/contents/src%2Fa.yaml?ref=main": `{"data":{"path":"src/a.yaml","sha":"aaa","type":"file","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte("- route: a\n")) + `"}}`,
		"POST /assets/v1/bu-1/repositories/orders/contents":                      `{"data":{"commit":{"sha":"c0ffee"}}}`,
	}
	for k, v := range extra {
		answers[k] = v
	}
	return &fakeAPI{answers: answers}
}

func sentFiles(api *fakeAPI) map[string]map[string]any {
	files := map[string]map[string]any{}
	for _, f := range api.last("POST").body["files"].([]any) {
		file := f.(map[string]any)
		files[file["path"].(string)] = file
	}
	return files
}

func TestProjectFilesListsThePathsOfTheProject(t *testing.T) {
	out, err := runWith(t, depsWith(inProd(), ordersAPI(nil)), "project", "files", "orders")
	if err != nil || out != "pom.xml\nsrc/a.yaml\n2 files in all at main\n" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	out, err = runWith(t, depsWith(inProd(), ordersAPI(nil)), "project", "files", "orders", "-q", "YAML", "-o", "json")
	if err != nil || !strings.Contains(out, `"total": 1`) || strings.Contains(out, "pom.xml") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestProjectReadPrintsTheFileAsItIs(t *testing.T) {
	out, err := runWith(t, depsWith(inProd(), ordersAPI(nil)), "project", "read", "orders", "src/a.yaml")
	if err != nil || out != "- route: a\n" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if _, err := runWith(t, depsWith(inProd(), ordersAPI(nil)), "project", "read", "orders", "../secret"); err == nil {
		t.Fatal("a path out of the project is read")
	}
}

func TestProjectWriteMakesOneCommit(t *testing.T) {
	file := filepath.Join(t.TempDir(), "b.jsonata")
	if err := os.WriteFile(file, []byte("$sum(a)"), 0o600); err != nil {
		t.Fatal(err)
	}
	api := ordersAPI(map[string]string{
		"GET /assets/v1/bu-1/repositories/orders/contents/src%2Fb.jsonata?ref=main": "!404 not found",
		"GET /assets/v1/bu-1/repositories/orders/contents/src%2Fc.yaml?ref=main":    "!404 not found",
		"GET /assets/v1/bu-1/repositories/orders/contents/pom.xml?ref=main":         `{"data":{"path":"pom.xml","sha":"p0m","type":"file"}}`,
	})
	out, err := runWith(t, depsWith(inProd(), api), "project", "write", "orders", "-m", "Rework",
		"--file", "src/b.jsonata="+file, "--move", "src/a.yaml=src/c.yaml", "--remove", "pom.xml")
	if err != nil || !strings.Contains(out, "commit c0ffee") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	files := sentFiles(api)
	for path, want := range map[string]string{"src/b.jsonata": "create", "src/c.yaml": "create", "src/a.yaml": "delete", "pom.xml": "delete"} {
		if files[path]["operation"] != want {
			t.Errorf("%s = %v, want %s", path, files[path], want)
		}
	}
	if files["src/c.yaml"]["content"] != base64.StdEncoding.EncodeToString([]byte("- route: a\n")) {
		t.Errorf("the renamed file lost its content: %v", files["src/c.yaml"])
	}
}

func TestProjectWriteMakesTheEmptyProjectBuildable(t *testing.T) {
	route := filepath.Join(t.TempDir(), "r.yaml")
	if err := os.WriteFile(route, []byte("- from:\n    uri: timer:tick\n    steps:\n      - to: jsonata:orders.jsonata\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	api := ordersAPI(map[string]string{ordersRepo: `{"data":{"name":"orders","default_branch":"main","empty":true}}`})
	if _, err := runWith(t, depsWith(inProd(), api), "project", "write", "orders", "-m", "First route",
		"--file", "src/main/resources/r.yaml="+route, "--regenerate-pom"); err != nil {
		t.Fatal(err)
	}
	files := sentFiles(api)
	pom, _ := base64.StdEncoding.DecodeString(files["pom.xml"]["content"].(string))
	if files["pom.xml"]["operation"] != "create" || !strings.Contains(string(pom), "camel-quarkus-jsonata") {
		t.Fatalf("pom.xml = %s", pom)
	}
	if files[".camel.json"]["operation"] != "create" || !strings.Contains(string(pom), "camel-quarkus-opentelemetry2") {
		t.Fatalf("an integration built from this project sends no metrics: %s", pom)
	}
}

func TestProjectWriteRefusesWhatItCannotDo(t *testing.T) {
	for name, args := range map[string][]string{
		"nothing given":       {},
		"a path outside":      {"--remove", "../x"},
		"the folder of git":   {"--remove", ".git/config"},
		"a file twice":        {"--remove", "src/a.yaml", "--move", "src/a.yaml=src/c.yaml"},
		"a file that is gone": {"--remove", "gone.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			api := ordersAPI(map[string]string{"GET /assets/v1/bu-1/repositories/orders/contents/gone.yaml?ref=main": "!404 not found"})
			_, err := runWith(t, depsWith(inProd(), api), append([]string{"project", "write", "orders", "-m", "x"}, args...)...)
			if err == nil {
				t.Fatal("accepted")
			}
			for _, call := range api.calls {
				if call.method == "POST" {
					t.Fatal("something was sent")
				}
			}
		})
	}
}

func TestRollbackDeploysARevisionOfTheEnvironment(t *testing.T) {
	const revision = "/platform/v1/integrations/a1/revisions/20261220"
	api := &fakeAPI{answers: map[string]string{
		"GET /platform/v1/integrations/envs/nabc/states": integrationStates,
		"GET " + revision:                `{"version":"20261220","envName":"nabc"}`,
		"POST " + revision + "/rollback": `{}`,
	}}
	if _, err := runWith(t, depsWith(inProd(), api), "integration", "rollback", "orders", "20261220"); err != nil {
		t.Fatal(err)
	}
	if got := api.last("POST").path; got != revision+"/rollback" {
		t.Fatalf("path = %s", got)
	}

	api.calls = nil
	api.answers["GET "+revision] = `{"version":"20261220","envName":"other"}`
	_, err := runWith(t, depsWith(inProd(), api), "integration", "rollback", "orders", "20261220")
	if err == nil || !strings.Contains(err.Error(), "other") {
		t.Fatalf("err = %v", err)
	}
	for _, call := range api.calls {
		if call.method == "POST" {
			t.Fatal("the revision of another environment was deployed")
		}
	}
}

func TestApplyStartsTheLastBuildAgain(t *testing.T) {
	const at = "POST /platform/v1/integrations/a1/envs/nabc/"
	api := &fakeAPI{answers: map[string]string{
		"GET /platform/v1/integrations/envs/nabc/states": integrationStates,
		at + "redeploy": `{"workflow":"workflow-nabc","build":"kit-1"}`,
	}}
	out, err := runWith(t, depsWith(inProd(), api), "integration", "apply", "orders", "--last-build")
	if err != nil || !strings.Contains(out, "kit-1") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if _, err := runWith(t, depsWith(inProd(), api), "stream", "topic", "apply", "orders", "--last-build"); err == nil {
		t.Fatal("a topic has no build")
	}
}
