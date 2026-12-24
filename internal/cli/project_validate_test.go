package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/validate"
)

func validated(t *testing.T, files map[string]string, answers map[string]string) validation {
	t.Helper()
	api := ordersAPI(answers)
	inArchive := map[string]string{}
	for name, content := range files {
		inArchive["orders-main/"+name] = content
	}
	api.archive = zipOf(t, inArchive)
	srv, _ := catalogServer(t)
	ctx := inProd()
	ctx.c.PlatformURL = srv.URL
	d := depsWith(ctx, api)
	d.Home = t.TempDir()
	out, err := runWith(t, d, "project", "validate", "orders", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var v validation
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return v
}

func (v validation) says(severity, file, text string) bool {
	for _, p := range v.Problems {
		if p.Severity == severity && p.File == file && strings.Contains(p.Message, text) {
			return true
		}
	}
	return false
}

func TestProjectValidateGivesTheProblemsWithTheirFile(t *testing.T) {
	const file = "src/main/resources/camel/a.camel.yaml"
	v := validated(t, map[string]string{file: "- from:\n    uri: timer:a\n    steps:\n      - to: nope:x\n"}, nil)
	if v.Valid || v.Ref != "main" || v.Errors != 2 || !v.says(validate.Error, file, "component nope") || !v.says(validate.Error, "pom.xml", "no pom.xml") {
		t.Fatalf("%+v", v)
	}
	if len(v.Notes) != 1 || !strings.Contains(v.Notes[0], "were not checked") {
		t.Errorf("the catalog of the test has no kamelets for Quarkus: %q", v.Notes)
	}
}

func TestProjectValidateChecksTheSchemasOfTheProject(t *testing.T) {
	const file = "src/main/resources/api/orders.json"
	contract := `{"openapi":"3.0.2","paths":{"/orders":{"get":{"operationId":"list"},"post":{"operationId":"create"}}}}`
	links := func(version, of string) string {
		data, _ := json.Marshal(schemaLinks{Schemas: []schemaLink{{BusinessUnit: "bu-1", Schema: "orders", Version: version, Type: "OPENAPI", File: file, FileFingerprint: fingerprint([]byte(of))}}})
		return string(data)
	}
	route := "- rest:\n    path: /v1\n    get:\n      - path: /orders\n        to: direct:a\n"
	versions := map[string]string{
		"GET " + schemasPath + "/orders/versions?limit=1&offset=0&order=desc&orderby=globalId&state=ENABLED": `{"versions":[{"version":"1.1.0","state":"ENABLED"}],"count":2}`,
	}
	v := validated(t, map[string]string{file: contract, linksFile: links("1.0.0", "other"), "src/main/resources/camel/a.camel.yaml": route}, versions)
	for _, text := range []string{"was changed in the project", "newer version, 1.1.0", "operation create of the contract, POST /orders"} {
		if !v.says(validate.Warning, file, text) {
			t.Errorf("no %q in %+v", text, v.Problems)
		}
	}
	if v.says(validate.Warning, file, "operation list") {
		t.Error("an operation that is served is reported")
	}
	v = validated(t, map[string]string{file: contract, linksFile: links("1.1.0", contract), "src/main/resources/camel/a.camel.yaml": route + "    post:\n      - path: /orders\n        to: direct:b\n"}, versions)
	for _, p := range v.Problems {
		if p.File == file {
			t.Errorf("%+v", p)
		}
	}
	v = validated(t, map[string]string{linksFile: links("1.1.0", contract)}, versions)
	if !v.says(validate.Error, linksFile, "is not in the project") {
		t.Errorf("%+v", v.Problems)
	}
}

func TestProjectHistoryGivesTheCommits(t *testing.T) {
	api := ordersAPI(map[string]string{
		"GET /assets/v1/bu-1/repositories/orders/commits?branch=main&limit=2&page=3&path=src": `{"data":[
			{"sha":"0123456789abcdef","commit":{"message":"Split the routes\n\nBy role","author":{"name":"Ada","email":"ada@example.com","date":"2026-12-01T10:00:00Z"}},"files":[{"filename":"src/a.yaml"}]}]}`,
	})
	out, err := runWith(t, depsWith(inProd(), api), "project", "history", "orders", "--page-size", "2", "--page", "3", "--path", "src/")
	if err != nil || !strings.Contains(out, "0123456789  ") || !strings.Contains(out, "Split the routes") || strings.Contains(out, "By role") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	out, err = runWith(t, depsWith(inProd(), api), "project", "history", "orders", "--page-size", "2", "--page", "3", "--path", "src", "-o", "json")
	if err != nil || !strings.Contains(out, "By role") || !strings.Contains(out, `"src/a.yaml"`) || strings.Contains(out, "example.com") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if _, err := runWith(t, depsWith(inProd(), api), "project", "history", "orders", "--page-size", "51"); err == nil {
		t.Fatal("a page of 51 is accepted")
	}
}

func TestDifferences(t *testing.T) {
	from := map[string][]byte{"same": []byte("a\n"), "gone": []byte("a\nb\n"), "changed": []byte("a\r\n-- b\nc"), "image": {0xff, 0xfe}}
	to := map[string][]byte{"same": []byte("a\n"), "new": []byte("a\n"), "changed": []byte("a\nB\nc"), "image": {0xff, 0xfd}}
	got := differences(from, to, false)
	want := []fileDiff{
		{Path: "changed", Change: "changed", Added: 1, Removed: 1, Diff: "@@ -1,3 +1,3 @@\n a\n--- b\n+B\n c\n"},
		{Path: "gone", Change: "removed", Removed: 2, Diff: "@@ -1,2 +0,0 @@\n-a\n-b\n"},
		{Path: "image", Change: "changed", Note: "Not a text file"},
		{Path: "new", Change: "added", Added: 1, Diff: "@@ -0,0 +1 @@\n+a\n"},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got  %+v\nwant %+v", got[i], want[i])
		}
	}
	if s := differences(from, to, true); s[0].Diff != "" || s[0].Added != 1 {
		t.Errorf("%+v", s[0])
	}
	long := []byte(strings.Repeat("0123456789\n", mostDiff/10))
	if two := differences(nil, map[string][]byte{"long": long, "z": []byte("a\n")}, false); two[0].Diff != "" || two[0].Note == "" || two[1].Diff == "" {
		t.Errorf("a long file hides the others: %q", two[0].Note)
	}
	if one := differences(nil, map[string][]byte{"long": long}, false); one[0].Diff == "" || len(one[0].Diff) > mostDiff+10 || one[0].Note == "" {
		t.Errorf("a long file asked for alone: %d bytes, %q", len(one[0].Diff), one[0].Note)
	}
}
