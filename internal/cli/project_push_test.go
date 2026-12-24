package cli

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/project"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func sha(content string) string { return project.BlobSHA([]byte(content)) }

// ordersOnThePlatform is the project orders on main: routes.yaml, src/a.yaml, src/old.yaml.
func ordersOnThePlatform() map[string]string {
	return map[string]string{
		"GET /assets/v1/repositories/bu-1/orders": `{"data":{"name":"orders","default_branch":"main"}}`,
		"GET /assets/v1/bu-1/repositories/orders/contents?ref=main": fmt.Sprintf(`{"success":true,"data":[
		  {"name":"routes.yaml","path":"routes.yaml","sha":%q,"type":"file"},
		  {"name":"src","path":"src","type":"dir"}]}`, sha("- from: kafka")),
		"GET /assets/v1/bu-1/repositories/orders/contents/src?ref=main": fmt.Sprintf(`{"success":true,"data":[
		  {"name":"a.yaml","path":"src/a.yaml","sha":%q,"type":"file"},
		  {"name":"old.yaml","path":"src/old.yaml","sha":"0ld","type":"file"}]}`, sha("a")),
		"POST /assets/v1/bu-1/repositories/orders/contents": `{"success":true,"data":{"commit":{"sha":"c0ffee"}}}`,
	}
}

func TestProjectPushSendsWhatDiffersInOneCommit(t *testing.T) {
	inTempDir(t)
	writeFiles(t, "orders", map[string]string{
		"routes.yaml":  "- from: kafka",
		"src/a.yaml":   "a changed",
		"src/new.yaml": "new",
		".git/HEAD":    "ref: refs/heads/main",
		".rmiaignore":  "*.log\n",
		"debug.log":    "x",
	})
	api := &fakeAPI{answers: ordersOnThePlatform()}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "push", "orders", "-m", "Change a")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	post := api.last("POST")
	if post.body["branch"] != "main" || post.body["message"] != "Change a" {
		t.Fatalf("body = %+v", post.body)
	}
	got := map[string]map[string]any{}
	for _, f := range post.body["files"].([]any) {
		file := f.(map[string]any)
		got[file["path"].(string)] = file
	}
	if len(got) != 3 || got["src/a.yaml"]["operation"] != "update" || got["src/a.yaml"]["sha"] != sha("a") ||
		got["src/new.yaml"]["operation"] != "create" || got[".rmiaignore"]["operation"] != "create" {
		t.Fatalf("files = %+v", got)
	}
	if got["src/new.yaml"]["content"] != base64.StdEncoding.EncodeToString([]byte("new")) {
		t.Fatalf("content = %v", got["src/new.yaml"]["content"])
	}
	for _, want := range []string{"c0ffee", "src/old.yaml", "--delete"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestProjectPushDeletesOnlyWithDelete(t *testing.T) {
	inTempDir(t)
	writeFiles(t, "orders", map[string]string{"routes.yaml": "- from: kafka", "src/a.yaml": "a"})
	api := &fakeAPI{answers: ordersOnThePlatform()}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "push", "orders", "-m", "Drop old", "--delete"); err != nil {
		t.Fatal(err)
	}
	files := api.last("POST").body["files"].([]any)
	file := files[0].(map[string]any)
	if len(files) != 1 || file["operation"] != "delete" || file["path"] != "src/old.yaml" || file["sha"] != "0ld" || file["content"] != nil {
		t.Fatalf("files = %+v", files)
	}
}

func TestProjectPushWithNothingChangedSendsNothing(t *testing.T) {
	inTempDir(t)
	writeFiles(t, "orders", map[string]string{"routes.yaml": "- from: kafka", "src/a.yaml": "a", "src/old.yaml": "x"})
	answers := ordersOnThePlatform()
	answers["GET /assets/v1/bu-1/repositories/orders/contents/src?ref=main"] = fmt.Sprintf(`{"data":[
	  {"name":"a.yaml","path":"src/a.yaml","sha":%q,"type":"file"},{"name":"old.yaml","path":"src/old.yaml","sha":%q,"type":"file"}]}`, sha("a"), sha("x"))
	api := &fakeAPI{answers: answers}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "push", "orders", "-m", "Nothing")
	if err != nil || !strings.Contains(out, "Nothing to push: orders is the same as main") || api.last("POST").path != "" {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestProjectPushDryRunListsAndSendsNothing(t *testing.T) {
	inTempDir(t)
	writeFiles(t, "here", map[string]string{"routes.yaml": "- from: http"})
	api := &fakeAPI{answers: ordersOnThePlatform()}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "push", "here", "--project", "orders", "-m", "x", "--dry-run", "--branch", "main")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "OPERATION") || !strings.Contains(out, "update") || !strings.Contains(out, "routes.yaml") || api.last("POST").path != "" {
		t.Fatalf("out:\n%s", out)
	}
}

func TestProjectPushOfNamedFilesReadsEachOne(t *testing.T) {
	inTempDir(t)
	writeFiles(t, "orders", map[string]string{"src/a.yaml": "a changed", "other.yaml": "not named"})
	answers := ordersOnThePlatform()
	answers["GET /assets/v1/bu-1/repositories/orders/contents/src%2Fa.yaml?ref=main"] = fmt.Sprintf(`{"data":{"name":"a.yaml","path":"src/a.yaml","sha":%q,"type":"file"}}`, sha("a"))
	answers["GET /assets/v1/bu-1/repositories/orders/contents/src%2Fgone.yaml?ref=main"] = `{"data":{"name":"gone.yaml","path":"src/gone.yaml","sha":"g0ne","type":"file"}}`
	api := &fakeAPI{answers: answers}
	d := depsWith(inBusinessUnit(nil), api)

	_, err := runWith(t, d, "project", "push", "orders", "-m", "x", "--file", "src/gone.yaml")
	if err == nil || !strings.Contains(err.Error(), "--delete") || api.last("POST").path != "" {
		t.Fatalf("err = %v", err)
	}
	if _, err := runWith(t, d, "project", "push", "orders", "-m", "x", "--file", "src/a.yaml", "--file", "src/gone.yaml", "--delete"); err != nil {
		t.Fatal(err)
	}
	files := api.last("POST").body["files"].([]any)
	if len(files) != 2 || files[0].(map[string]any)["operation"] != "update" || files[1].(map[string]any)["operation"] != "delete" {
		t.Fatalf("files = %+v", files)
	}
	for _, c := range api.calls {
		if c.path == "/assets/v1/bu-1/repositories/orders/contents?ref=main" {
			t.Fatal("the whole tree was read")
		}
	}
}

func TestProjectPushOnAChangedProjectSaysToFetchAgain(t *testing.T) {
	inTempDir(t)
	writeFiles(t, "orders", map[string]string{"routes.yaml": "- from: http"})
	answers := ordersOnThePlatform()
	answers["POST /assets/v1/bu-1/repositories/orders/contents"] = `!409 sha does not match`
	_, err := runWith(t, depsWith(inBusinessUnit(nil), &fakeAPI{answers: answers}), "project", "push", "orders", "-m", "x")
	if err == nil || !strings.Contains(err.Error(), "rmia project fetch orders") {
		t.Fatalf("err = %v", err)
	}
}

func TestProjectPushNeedsAMessageAndAKnownProject(t *testing.T) {
	inTempDir(t)
	writeFiles(t, "orders", map[string]string{"a": "a"})
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), &fakeAPI{}), "project", "push", "orders"); err == nil || !strings.Contains(err.Error(), "message") {
		t.Fatalf("err = %v", err)
	}
	api := &fakeAPI{answers: map[string]string{"GET /assets/v1/repositories/bu-1/orders": `!404 Repository not found`}}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "push", "orders", "-m", "x"); err == nil || !strings.Contains(err.Error(), "no project orders") {
		t.Fatalf("err = %v", err)
	}
}

func TestProjectPushRegeneratesThePom(t *testing.T) {
	const ftp = "<dependency><groupId>org.apache.camel.quarkus</groupId><artifactId>camel-quarkus-ftp</artifactId></dependency>"
	files := map[string]string{
		"pom.xml":                       "<project>\n  <dependencies>\n    " + ftp + "\n  </dependencies>\n</project>\n",
		"src/main/resources/route.yaml": "- from:\n    uri: timer:t\n    steps:\n      - unmarshal:\n          csv: {}\n",
	}
	answers := ordersOnThePlatform()
	answers["GET /assets/v1/bu-1/repositories/orders/contents/pom.xml?ref=main"] = `{"data":{"name":"pom.xml","path":"pom.xml","sha":"p0m","type":"file"}}`
	const manifest = "GET /assets/v1/bu-1/repositories/orders/contents/.camel.json?ref=main"
	answers[manifest] = "!404 not found"
	push := func(t *testing.T, more ...string) (string, *fakeAPI, error) {
		api := &fakeAPI{answers: answers}
		out, err := runWith(t, depsWith(inBusinessUnit(nil), api), append([]string{"project", "push", "orders", "-m", "Read CSV"}, more...)...)
		return out, api, err
	}
	onDisk := func() string {
		data, _ := os.ReadFile(filepath.Join("orders", "pom.xml"))
		return string(data)
	}
	sent := func(api *fakeAPI) string {
		for _, f := range api.last("POST").body["files"].([]any) {
			if file := f.(map[string]any); file["path"] == "pom.xml" {
				data, _ := base64.StdEncoding.DecodeString(file["content"].(string))
				return string(data)
			}
		}
		return ""
	}

	inTempDir(t)
	writeFiles(t, "orders", files)
	out, api, err := push(t, "--regenerate-pom", "--dry-run")
	if err != nil || onDisk() != files["pom.xml"] || api.last("POST").path != "" ||
		!strings.Contains(out, "camel-quarkus-csv") || !strings.Contains(out, "--prune-pom") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err = push(t, "--regenerate-pom", "--file", "pom.xml", "--dry-run"); err != nil || strings.Count(out, "update") != 1 || !strings.Contains(out, "create      .camel.json") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, api, err = push(t); err != nil || sent(api) != files["pom.xml"] {
		t.Fatalf("without the option, pom.xml goes as it is: %v", err)
	}
	if _, api, err = push(t, "--regenerate-pom"); err != nil || sent(api) != onDisk() ||
		!strings.Contains(onDisk(), "camel-quarkus-csv") || !strings.Contains(onDisk(), "camel-quarkus-ftp") {
		t.Fatalf("%v\n%s", err, onDisk())
	}
	if _, _, err = push(t, "--regenerate-pom", "--prune-pom"); err != nil || strings.Contains(onDisk(), "camel-quarkus-ftp") {
		t.Fatalf("%v\n%s", err, onDisk())
	}

	if err := os.Remove(filepath.Join("orders", ".camel.json")); err != nil {
		t.Fatal(err)
	}
	answers[manifest] = `{"data":{"name":".camel.json","path":".camel.json","sha":"m4n","type":"file"}}`
	if _, api, err = push(t, "--regenerate-pom"); err == nil || api.last("POST").path != "" {
		t.Fatalf("the .camel.json of the project was replaced: %v", err)
	}

	if _, _, err = push(t, "--prune-pom"); err == nil {
		t.Fatal("--prune-pom alone is refused")
	}
	writeFiles(t, "orders", map[string]string{".camel.json": `{"generatePom": false}`})
	if _, api, err = push(t, "--regenerate-pom"); err == nil || api.last("POST").path != "" {
		t.Fatalf("a project that keeps its pom.xml: %v", err)
	}
}
