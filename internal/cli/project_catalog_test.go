package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var catalogFiles = map[string]string{
	"/build/camel-catalog/index.json": `{"definitions":[
	  {"name":"Camel Main 4.14.5","version":"4.14.5","runtime":"Main","fileName":"camel-main/4.14.5/index-old.json"},
	  {"name":"Camel Main 4.18.0","version":"4.18.0","runtime":"Main","fileName":"camel-main/4.18.0/index-a1.json"},
	  {"name":"Camel Quarkus 3.32.0","version":"3.32.0","runtime":"Quarkus","fileName":"camel-quarkus/3.32.0/index-q1.json"}]}`,
	"/build/camel-catalog/camel-quarkus/3.32.0/index-q1.json": `{"name":"Camel Quarkus 3.32.0","version":"3.32.0","runtime":"Quarkus","catalogs":{
	  "components":{"file":"components-q1.json"}}}`,
	"/build/camel-catalog/camel-quarkus/3.32.0/components-q1.json": `{"timer":{"component":{"kind":"component","name":"timer"}},"direct":{"component":{"kind":"component","name":"direct"}}}`,
	"/build/camel-catalog/camel-main/4.18.0/index-a1.json": `{"name":"Camel Main 4.18.0","version":"4.18.0","runtime":"Main","catalogs":{
	  "components":{"file":"components-c1.json"},"kamelets":{"file":"kamelets-k1.json"},"patterns":{"file":"patterns-p1.json"}}}`,
	"/build/camel-catalog/camel-main/4.18.0/components-c1.json": `{
	  "kafka":{"component":{"kind":"component","name":"kafka","title":"Kafka","description":"Send and receive messages to/from an Apache Kafka broker.","label":"messaging","supportLevel":"Stable","groupId":"org.apache.camel","artifactId":"camel-kafka","version":"4.18.0","scheme":"kafka","syntax":"kafka:topic"},
	    "properties":{"topic":{"index":0,"kind":"path","displayName":"Topic","group":"common","required":true,"type":"string","description":"Name of the topic"},
	      "saslJaasConfig":{"index":2,"kind":"parameter","displayName":"SASL JAAS Config","group":"security","type":"string","secret":true,"description":"JAAS"},
	      "autoOffsetReset":{"index":1,"kind":"parameter","displayName":"Auto Offset Reset","group":"consumer","type":"string","enum":["latest","earliest","none"],"defaultValue":"latest","description":"What to do"}}},
	  "timer":{"component":{"kind":"component","name":"timer","title":"Timer","description":"Generate messages","label":"core,scheduling","supportLevel":"Stable","consumerOnly":true,"version":"4.18.0"},"properties":{}}}`,
	"/build/camel-catalog/camel-main/4.18.0/kamelets-k1.json": `{
	  "kafka-source":{"metadata":{"name":"kafka-source","annotations":{"camel.apache.org/catalog.version":"4.18.0","camel.apache.org/kamelet.support.level":"Stable"},"labels":{"camel.apache.org/kamelet.type":"source"}},
	    "spec":{"definition":{"title":"Kafka Source","description":"Receive data from Kafka topics.","required":["topic"],"properties":{"topic":{"title":"Topic Names","type":"string","example":"orders"},"autoCommitEnable":{"title":"Auto Commit","type":"boolean","default":true}}}}}}`,
	"/build/camel-catalog/camel-main/4.18.0/patterns-p1.json": `{
	  "split":{"model":{"name":"split","title":"Split","description":"Splits a single message into many sub-messages.","label":"eip,routing"},"properties":{"streaming":{"index":3,"kind":"attribute","displayName":"Streaming","type":"boolean","defaultValue":false,"description":"Stream"}}}}`,
}

func catalogServer(t *testing.T) (*httptest.Server, map[string]int) {
	t.Helper()
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		if r.Header.Get("Authorization") != "" {
			t.Errorf("the catalog was asked with a token")
		}
		body, ok := catalogFiles[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

// runInHome runs rmia with a home kept between calls, where the catalog is cached.
func runInHome(t *testing.T, platformURL, home string, args ...string) (string, error) {
	t.Helper()
	ctx := inBusinessUnit(nil)
	ctx.c.PlatformURL = platformURL
	var out bytes.Buffer
	d := depsWith(ctx, &fakeAPI{})
	d.Out, d.Err, d.Home = &out, &out, home
	root := NewRootCommand(d)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestCatalogRuntimesMarksTheNewestOfEachRuntime(t *testing.T) {
	srv, _ := catalogServer(t)
	out, err := runInHome(t, srv.URL, t.TempDir(), "project", "catalog", "runtimes")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	if !strings.Contains(lines[1], "main") || !strings.Contains(lines[1], "4.18.0") || !strings.Contains(lines[1], "*") ||
		strings.Contains(lines[2], "*") || !strings.Contains(lines[3], "quarkus") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestCatalogListSearchesAsTheEditorAndKeepsTheFiles(t *testing.T) {
	srv, hits := catalogServer(t)
	home := t.TempDir()
	out, err := runInHome(t, srv.URL, home, "project", "catalog", "list", "--query", "kafka")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "component   kafka ") || !strings.HasPrefix(lines[2], "kamelet     kafka-source") ||
		!strings.Contains(lines[2], "source") {
		t.Fatalf("out:\n%s", out)
	}
	if _, err := runInHome(t, srv.URL, home, "project", "catalog", "list", "--kind", "component", "--tag", "consumerOnly"); err != nil {
		t.Fatal(err)
	}
	if hits["/build/camel-catalog/camel-main/4.18.0/components-c1.json"] != 1 || hits["/build/camel-catalog/camel-main/4.18.0/index-a1.json"] != 1 {
		t.Fatalf("hits = %v", hits)
	}
	if _, err := runInHome(t, srv.URL, home, "project", "catalog", "list", "--kind", "component", "--refresh"); err != nil {
		t.Fatal(err)
	}
	if hits["/build/camel-catalog/camel-main/4.18.0/components-c1.json"] != 2 {
		t.Fatalf("--refresh did not download again: %v", hits)
	}
}

func TestCatalogListFiltersOnEveryTagGiven(t *testing.T) {
	srv, _ := catalogServer(t)
	out, err := runInHome(t, srv.URL, t.TempDir(), "project", "catalog", "list", "--tag", "core", "--tag", "consumerOnly", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var tiles []map[string]any
	if err := json.Unmarshal([]byte(out), &tiles); err != nil || len(tiles) != 1 || tiles[0]["name"] != "timer" {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestCatalogShowGivesThePropertiesOfAComponent(t *testing.T) {
	srv, _ := catalogServer(t)
	out, err := runInHome(t, srv.URL, t.TempDir(), "project", "catalog", "show", "kafka")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"component kafka: Kafka", "kafka:topic", "org.apache.camel:camel-kafka:4.18.0", "string: latest|earliest|none", "string, secret"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "autoOffsetReset") > strings.Index(out, "saslJaasConfig") {
		t.Errorf("properties not in the order of the catalog:\n%s", out)
	}
}

func TestCatalogShowOfAKameletAndAProcessor(t *testing.T) {
	srv, _ := catalogServer(t)
	home := t.TempDir()
	out, err := runInHome(t, srv.URL, home, "project", "catalog", "show", "kafka-source", "--kind", "kamelet")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"type       source", "orders", "Topic Names"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	out, err = runInHome(t, srv.URL, home, "project", "catalog", "show", "split", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil || raw["model"].(map[string]any)["name"] != "split" {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := runInHome(t, srv.URL, home, "project", "catalog", "show", "nothing"); err == nil || !strings.Contains(err.Error(), "rmia project catalog list") {
		t.Fatalf("err = %v", err)
	}
}

func TestCatalogTakesAnotherAddressAndAVersion(t *testing.T) {
	srv, hits := catalogServer(t)
	_, err := runInHome(t, "https://unused.example", t.TempDir(), "project", "catalog", "list", "--catalog-url", srv.URL+"/build/camel-catalog/index.json", "--version", "4.14.5")
	if err == nil || hits["/build/camel-catalog/camel-main/4.14.5/index-old.json"] != 1 {
		t.Fatalf("err = %v, hits = %v", err, hits)
	}
	if _, err := runInHome(t, srv.URL, t.TempDir(), "project", "catalog", "list", "--runtime", "camel-k"); err == nil || !strings.Contains(err.Error(), "springboot") {
		t.Fatalf("err = %v", err)
	}
}

func TestCatalogListIsPaginatedAndSaysTheTotal(t *testing.T) {
	srv, _ := catalogServer(t)
	home := t.TempDir()
	out, err := runInHome(t, srv.URL, home, "project", "catalog", "list", "--page-size", "3", "--page", "2")
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 3 || !strings.HasPrefix(lines[2], "4 entries in all") {
		t.Fatalf("out:\n%s", out)
	}
	if out, err := runInHome(t, srv.URL, home, "project", "catalog", "list", "--page", "9"); err != nil || strings.Contains(out, "kafka") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := runInHome(t, srv.URL, home, "project", "catalog", "list", "--page-size", "0"); err == nil {
		t.Fatal("a page of 0 entries was accepted")
	}
}

func TestCatalogShowKeepsThePropertiesThatHoldAText(t *testing.T) {
	srv, _ := catalogServer(t)
	out, err := runInHome(t, srv.URL, t.TempDir(), "project", "catalog", "show", "kafka", "--query", "OFFSET")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "autoOffsetReset") || strings.Contains(out, "saslJaasConfig") || !strings.Contains(out, "kafka:topic") {
		t.Fatalf("out:\n%s", out)
	}
}

// The hosted server has no home: the files stay in memory, and nothing is written.
func TestMCPCatalogAnswersInTextAndReadsTheFilesOnce(t *testing.T) {
	srv, hits := catalogServer(t)
	dir := t.TempDir()
	t.Chdir(dir)
	ctx := inBusinessUnit(nil)
	ctx.c.PlatformURL = srv.URL
	d := depsWith(ctx, &fakeAPI{})
	d.Home = ""
	agent := agentOf(t, d)
	call := func(name string, input map[string]any) string {
		t.Helper()
		result, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: input})
		if err != nil || result.IsError {
			t.Fatalf("err = %v, result = %+v", err, result)
		}
		return textOf(t, result)
	}
	list := call("project_catalog_list", map[string]any{"query": "kafka", "page_size": 1})
	if !strings.Contains(list, "kafka") || !strings.Contains(list, "2 entries in all") || strings.Contains(list, "--page") {
		t.Errorf("list:\n%s", list)
	}
	if show := call("project_catalog_show", map[string]any{"name": "kafka", "query": "offset"}); !strings.Contains(show, "latest|earliest|none") || strings.HasPrefix(show, "{") {
		t.Errorf("show:\n%s", show)
	}
	if n := hits["/build/camel-catalog/camel-main/4.18.0/components-c1.json"]; n != 1 {
		t.Errorf("components read %d times", n)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("written: %v", entries)
	}
	tools, err := agent.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if schema, _ := json.Marshal(tool.InputSchema); strings.HasPrefix(tool.Name, "project_catalog") && strings.Contains(string(schema), "url") {
			t.Errorf("%s takes an address: %s", tool.Name, schema)
		}
	}
}
