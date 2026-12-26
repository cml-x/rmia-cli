package cli

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

const (
	wikiRoot = "/assets/v1/bu-1/repositories/orders/wiki"
	homeText = "# Orders\n\n| Étape | Rôle |\n|---|---|\n| 1 | reçoit |\n"
	homeRev  = "3f2a9c0d1e4b5a6978877665544332211ffeeddc"
)

func wikiAPI(extra map[string]string) *fakeAPI {
	last := `"last_commit":{"sha":"` + homeRev + `","message":"First\n","author":{"name":"Ada","date":"2026-12-26T10:00:00Z"}}`
	answers := map[string]string{
		"GET " + wikiRoot + "/pages?page=1&limit=50": `{"data":[{"title":"Home","sub_url":"Home",` + last + `},{"title":"Gestion des erreurs é","sub_url":"Gestion-des-erreurs-%C3%A9",` + last + `}]}`,
		"GET " + wikiRoot + "/page/Home":             `{"data":{"title":"Home","sub_url":"Home","content_base64":"` + base64.StdEncoding.EncodeToString([]byte(homeText)) + `",` + last + `}}`,
		"PATCH " + wikiRoot + "/page/Home":           `{"data":{"title":"Home","sub_url":"Home","last_commit":{"sha":"new"}}}`,
		"POST " + wikiRoot + "/new":                  `{"data":{"title":"Error handling","sub_url":"Error-handling","last_commit":{"sha":"new"}}}`,
	}
	for k, v := range extra {
		answers[k] = v
	}
	return ordersAPI(answers)
}

func textFile(t *testing.T, content string) string {
	file := filepath.Join(t.TempDir(), "page.md")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func changesOf(api *fakeAPI) (n int) {
	for _, c := range api.calls {
		if c.method != "GET" {
			n++
		}
	}
	return n
}

func TestWikiListGivesThePages(t *testing.T) {
	out, err := runWith(t, depsWith(inProd(), wikiAPI(nil)), "project", "wiki", "list", "orders")
	if err != nil || !strings.Contains(out, "Home") || !strings.Contains(out, "2 pages in all") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	out, err = runWith(t, depsWith(inProd(), wikiAPI(nil)), "project", "wiki", "list", "orders", "-q", "ERREURS", "-o", "json")
	if err != nil || !strings.Contains(out, `"total": 1`) || strings.Contains(out, `"Home"`) || !strings.Contains(out, homeRev) {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	out, err = runWith(t, depsWith(inProd(), wikiAPI(nil)), "project", "wiki", "list", "orders", "--page", "2", "--page-size", "1", "-o", "json")
	if err != nil || !strings.Contains(out, `"total": 2`) || !strings.Contains(out, `"Home"`) || strings.Contains(out, "Gestion") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestWikiListReadsEveryAnswer(t *testing.T) {
	api := wikiAPI(map[string]string{"GET " + wikiRoot + "/pages?page=2&limit=50": `{"data":[{"title":"Zoo","sub_url":"Zoo"}]}`})
	out, err := runWith(t, depsWith(inProd(), api), "project", "wiki", "list", "orders")
	if err != nil || !strings.Contains(out, "Zoo") || !strings.Contains(out, "3 pages in all") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestWikiTellsAnEmptyWikiFromAnAbsentProject(t *testing.T) {
	empty := map[string]string{"GET " + wikiRoot + "/pages?page=1&limit=50": `{"data":[],"count":0}`}
	out, err := runWith(t, depsWith(inProd(), wikiAPI(empty)), "project", "wiki", "list", "orders", "-o", "json")
	if err != nil || !strings.Contains(out, `"pages": []`) {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	empty[ordersRepo] = "!404 not found"
	if _, err := runWith(t, depsWith(inProd(), wikiAPI(empty)), "project", "wiki", "list", "orders"); err == nil || !strings.Contains(err.Error(), "no project orders") {
		t.Fatalf("err = %v", err)
	}
	elsewhere := map[string]string{"GET /assets/v1/bu-1/secrets": `{"data":{"provider":"GITLAB"}}`}
	if _, err := runWith(t, depsWith(inProd(), wikiAPI(elsewhere)), "project", "wiki", "list", "orders"); err == nil || !strings.Contains(err.Error(), "GITLAB") {
		t.Fatalf("err = %v", err)
	}
}

func TestWikiReadPrintsThePageAsItIs(t *testing.T) {
	out, err := runWith(t, depsWith(inProd(), wikiAPI(nil)), "project", "wiki", "read", "orders", "Home")
	if err != nil || out != homeText {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if _, err := runWith(t, depsWith(inProd(), wikiAPI(nil)), "project", "wiki", "read", "orders", "Nope"); err == nil || !strings.Contains(err.Error(), "no page Nope") {
		t.Fatalf("err = %v", err)
	}
}

func TestWikiPageIsReadByItsNameInAnAddress(t *testing.T) {
	const path = wikiRoot + "/page/Gestion-des-erreurs-%25C3%25A9"
	api := wikiAPI(map[string]string{"GET " + path: `{"data":{"content_base64":"b2s="}}`})
	out, err := runWith(t, depsWith(inProd(), api), "project", "wiki", "read", "orders", "Gestion des erreurs é")
	if err != nil || out != "ok" {
		t.Fatalf("out = %q, err = %v, calls = %+v", out, err, api.calls)
	}
}

func TestWikiWriteReplacesOrCreates(t *testing.T) {
	text := homeText + strings.Repeat("| é | ligne |\n", 9000)
	file := textFile(t, text)
	api := wikiAPI(nil)
	out, err := runWith(t, depsWith(inProd(), api), "project", "wiki", "write", "orders", "Home", "--file", file, "-m", "More", "--if-revision", homeRev)
	if err != nil || !strings.Contains(out, "Page Home updated") || !strings.Contains(out, "revision new") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	sent := api.last("PATCH").body
	if got, _ := base64.StdEncoding.DecodeString(sent["content_base64"].(string)); string(got) != text || sent["message"] != "More" || sent["title"] != "Home" {
		t.Fatalf("message = %v, title = %v, %d bytes for %d", sent["message"], sent["title"], len(got), len(text))
	}
	api = wikiAPI(map[string]string{"GET " + wikiRoot + "/pages?page=1&limit=50": `{"data":[]}`})
	out, err = runWith(t, depsWith(inProd(), api), "project", "wiki", "write", "orders", "Error handling", "--file", file)
	if err != nil || !strings.Contains(out, "created") || api.last("POST").body["title"] != "Error handling" {
		t.Fatalf("out = %q, err = %v, sent %v", out, err, api.last("POST").body["title"])
	}
}

func TestWikiWriteSendsNothingWhenItShouldNot(t *testing.T) {
	same, other := textFile(t, homeText), textFile(t, "x")
	api := wikiAPI(nil)
	out, err := runWith(t, depsWith(inProd(), api), "project", "wiki", "write", "orders", "Home", "--file", same, "-o", "json")
	if err != nil || !strings.Contains(out, `"change": "none"`) || changesOf(api) != 0 {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	for name, args := range map[string][]string{
		"another revision":          {"Home", "--file", other, "--if-revision", "old"},
		"an empty revision":         {"Home", "--file", other, "--if-revision", ""},
		"a revision without a page": {"New", "--file", other, "--if-revision", homeRev},
		"no file":                   {"Home"},
		"no title":                  {" ", "--file", other},
		"not a text":                {"Home", "--file", textFile(t, "\xff\xfe")},
	} {
		api := wikiAPI(nil)
		if _, err := runWith(t, depsWith(inProd(), api), append([]string{"project", "wiki", "write", "orders"}, args...)...); err == nil || changesOf(api) != 0 {
			t.Errorf("%s: err = %v, %d changes", name, err, changesOf(api))
		}
	}
	refused := wikiAPI(map[string]string{"PATCH " + wikiRoot + "/page/Home": "!403 Forbidden"})
	if _, err := runWith(t, depsWith(inProd(), refused), "project", "wiki", "write", "orders", "Home", "--file", other); err == nil {
		t.Error("a refusal of the platform is not an error")
	}
}

func TestWikiDeleteAsksForItsConfirmation(t *testing.T) {
	api := wikiAPI(nil)
	if _, err := runWith(t, depsWith(inProd(), api), "project", "wiki", "delete", "orders", "Home"); err == nil || len(api.calls) != 0 {
		t.Fatalf("err = %v, calls = %+v", err, api.calls)
	}
	out, err := runWith(t, depsWith(inProd(), api), "project", "wiki", "delete", "orders", "Home", "--yes")
	if err != nil || !strings.Contains(out, "deleted") || api.last("DELETE").path != wikiRoot+"/page/Home" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	api = wikiAPI(nil)
	if _, err := runWith(t, depsWith(inProd(), api), "project", "wiki", "delete", "orders", "Nope", "--yes"); err == nil || changesOf(api) != 0 {
		t.Fatalf("err = %v", err)
	}
}

func TestWikiToolsWriteAndRead(t *testing.T) {
	api := wikiAPI(nil)
	server, err := NewMCPServer(depsWith(inProd(), api), mcpserver.Selection{})
	if err != nil {
		t.Fatal(err)
	}
	session := connected(t, server)
	if text, failed := callText(t, session, "project_wiki_read", map[string]any{"project": "orders", "page": "Home"}); failed || !strings.Contains(text, homeRev) {
		t.Fatalf("%q", text)
	}
	text, failed := callText(t, session, "project_wiki_write", map[string]any{"project": "orders", "page": "Home", "message": "More", "if_revision": homeRev,
		"file": []any{map[string]any{"name": "Home.md", "content": "# Été"}}})
	if got, _ := base64.StdEncoding.DecodeString(api.last("PATCH").body["content_base64"].(string)); failed || string(got) != "# Été" || !strings.Contains(text, "updated") {
		t.Fatalf("%q, sent %q", text, got)
	}
}
