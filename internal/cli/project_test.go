package cli

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
)

const bu = "bu-1"

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, _ := w.Create(name)
		f.Write([]byte(content))
	}
	w.Close()
	return buf.Bytes()
}

func inTempDir(t *testing.T) {
	t.Helper()
	wd, _ := os.Getwd()
	dir := t.TempDir()
	os.Chdir(dir)
	t.Cleanup(func() { os.Chdir(wd) })
}

func TestProjectCreateFromATemplateWritesItsFilesHere(t *testing.T) {
	inTempDir(t)
	api := &fakeAPI{
		answers: map[string]string{
			"GET /assets/v1/bu-1/secrets":                                   `{"data":{"provider":"DEFAULT"}}`,
			"POST /assets/v1/repositories/camelx.io/kafka-to-http/generate": `{"data":{"name":"orders","default_branch":"main"}}`,
		},
		archive: zipOf(t, map[string]string{"orders-main/routes.yaml": "- from: kafka"}),
	}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "create", "Orders", "--template", "camelx.io/kafka-to-http")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	body := api.last("POST").body
	if body["name"] != "orders" || body["owner"] != bu || body["private"] != true || body["git_content"] != true {
		t.Fatalf("body = %+v", body)
	}
	data, err := os.ReadFile(filepath.Join("orders", "routes.yaml"))
	if err != nil || string(data) != "- from: kafka" {
		t.Fatalf("%q %v\n%s", data, err, out)
	}
	if api.last("GET").path != "/assets/v1/repositories/bu-1/orders/archive" {
		t.Fatalf("calls = %+v", api.calls)
	}
}

func TestProjectCreateWithoutTemplateIsEmptyAndNoFetchWritesNothing(t *testing.T) {
	inTempDir(t)
	api := &fakeAPI{answers: map[string]string{
		"GET /assets/v1/bu-1/secrets":       `{"data":{"provider":"GITLAB"}}`,
		"POST /assets/v1/repositories/bu-1": `{"data":{"name":"sandbox"}}`,
	}}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "create", "sandbox", "--no-fetch")
	if err != nil {
		t.Fatal(err)
	}
	if body := api.last("POST").body; body["auto_init"] != true || body["private"] != true {
		t.Fatalf("body = %+v", body)
	}
	if _, err := os.Stat("sandbox"); !os.IsNotExist(err) || !strings.Contains(out, "rmia project fetch sandbox") {
		t.Fatalf("stat = %v\n%s", err, out)
	}
}

func TestProjectCreateSetsUpTheManagedGitProviderWhenThereIsNone(t *testing.T) {
	inTempDir(t)
	api := &fakeAPI{answers: map[string]string{
		"GET /assets/v1/bu-1/secrets":       `!404 Secret not found for this project`,
		"POST /assets/v1/repositories/bu-1": `{"data":{"name":"sandbox"}}`,
	}}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "create", "sandbox", "--no-fetch"); err != nil {
		t.Fatal(err)
	}
	first := api.calls[1]
	if first.path != "/assets/v1/bu-1/secrets" || first.body["provider"] != "DEFAULT" {
		t.Fatalf("calls = %+v", api.calls)
	}
}

func TestProjectCreateRefusesAFolderWithFilesBeforeCreating(t *testing.T) {
	inTempDir(t)
	os.MkdirAll("orders", 0o755)
	os.WriteFile(filepath.Join("orders", "x"), []byte("x"), 0o644)
	api := &fakeAPI{}
	_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "create", "orders")
	if err == nil || !strings.Contains(err.Error(), "not empty") || len(api.calls) != 0 {
		t.Fatalf("err = %v, calls = %+v", err, api.calls)
	}
}

func TestProjectFetchTakesTheRefAndTheFolder(t *testing.T) {
	inTempDir(t)
	api := &fakeAPI{archive: zipOf(t, map[string]string{"top/a.txt": "a"})}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "fetch", "orders", "--ref", "release/1.0", "--dir", "here"); err != nil {
		t.Fatal(err)
	}
	if api.last("GET").path != "/assets/v1/repositories/bu-1/orders/archive?ref=release%2F1.0" {
		t.Fatalf("calls = %+v", api.calls)
	}
	if _, err := os.Stat(filepath.Join("here", "a.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestProjectNameFollowsTheConsole(t *testing.T) {
	_, err := runWith(t, depsWith(inBusinessUnit(nil), &fakeAPI{}), "project", "create", "_bad", "--no-fetch")
	if err == nil || !strings.Contains(err.Error(), "starts with a letter or a digit") {
		t.Fatalf("err = %v", err)
	}
}

func TestProjectDeleteNeedsYes(t *testing.T) {
	api := &fakeAPI{}
	_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "delete", "orders")
	if err == nil || !strings.Contains(err.Error(), "--yes") || len(api.calls) != 0 {
		t.Fatalf("err = %v", err)
	}
}

func TestGitSourceSetReadsTheTokenFromTheEnvironmentAndUpdatesOnConflict(t *testing.T) {
	t.Setenv("RMIA_GIT_TOKEN", "glpat-x")
	api := &fakeAPI{answers: map[string]string{"POST /assets/v1/bu-1/secrets": `!409 Secret already exists for this project. Use PATCH to update.`}}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "git-source", "set", "--provider", "gitlab", "--group", "acme/integrations/"); err != nil {
		t.Fatal(err)
	}
	body := api.last("PATCH").body
	if body["provider"] != "GITLAB" || body["password"] != "glpat-x" || body["group_path"] != "acme/integrations" || body["auth_type"] != "TOKEN" {
		t.Fatalf("body = %+v", body)
	}
}

func TestTemplatesPutBlankFirstAndNameTheirSource(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{"POST /assets/v1/multi-search": `{"results":[
	  {"indexUid":"camelx-io","hits":[{"name":"kafka","fullName":"camelx.io/kafka-to-http","category":"Messaging"},{"name":"blank","fullName":"camelx.io/blank"}]},
	  {"indexUid":"bu-1","hits":[{"name":"mine","fullName":"bu-1/mine"}]}]}`}}
	out, err := runWith(t, depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api), "project", "templates")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[1], "camelx.io/blank") || !strings.Contains(out, "Custom") || strings.Count(out, "camelx.io/blank") != 1 {
		t.Fatalf("out:\n%s", out)
	}
	if queries := api.last("POST").body["queries"].([]any); len(queries) != 3 {
		t.Fatalf("queries = %v", queries)
	}
}
