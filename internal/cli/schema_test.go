package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const schemasPath = "/assets/v1/bu-1/schemas"

const checksPath = "POST /assets/v1/bu-1/schema-checks"

func schemaAPI(extra map[string]string) *fakeAPI {
	versions := func(query string) string {
		return "GET " + schemasPath + "/orders/versions?" + query
	}
	published := `{"version":"1.0.0","state":"ENABLED","contentId":41,"globalId":77}`
	draft := `{"version":"1.1.0","state":"DRAFT","contentId":42,"globalId":78}`
	answers := map[string]string{
		"GET " + schemasPath + "/orders":                                       `{"groupId":"bu-1","artifactId":"orders","name":"Orders API","artifactType":"OPENAPI","labels":{"domain":"sales"},"owner":"u-1"}`,
		"GET " + schemasPath + "/new":                                          "!404 not found",
		versions("limit=100&offset=0&order=desc&orderby=globalId"):             `{"versions":[` + draft + `,` + published + `],"count":2}`,
		versions("limit=1&offset=0&order=desc&orderby=globalId&state=ENABLED"): `{"versions":[` + published + `],"count":1}`,
		"GET " + schemasPath + "/orders/versions/1.0.0":                        published,
		"GET " + schemasPath + "/orders/versions/1.1.0":                        draft,
		"TEXT " + schemasPath + "/orders/versions/1.0.0/content":               "openapi: 3.0.2\n",
		"TEXT " + schemasPath + "/orders/versions/1.1.0/content":               "openapi: 3.0.3\n",
		checksPath: `{"valid":true,"problems":[],"validity":"SYNTAX_ONLY","compatibility":"NONE","comparedWith":[]}`,
	}
	for k, v := range extra {
		answers[k] = v
	}
	return &fakeAPI{answers: answers}
}

func schemaFileOf(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "schema")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func wrote(api *fakeAPI) bool {
	for _, call := range api.calls {
		if call.method != "GET" && "POST "+call.path != checksPath {
			return true
		}
	}
	return false
}

func TestSchemaShowGivesTheLastPublishedVersionWithoutTheIdentifiersOfTheRegistry(t *testing.T) {
	out, err := runWith(t, depsWith(inProd(), schemaAPI(nil)), "schema", "show", "orders", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"version": "1.0.0"`, `"content": "openapi: 3.0.2\n"`, `"sha256": "` + fingerprint([]byte("openapi: 3.0.2\n")) + `"`} {
		if !strings.Contains(out, want) {
			t.Errorf("%s is not in %s", want, out)
		}
	}
	for _, internal := range []string{"globalId", "contentId", "groupId", "bu-1", "owner"} {
		if strings.Contains(out, internal) {
			t.Errorf("%s is shown: %s", internal, out)
		}
	}
}

func TestSchemaPublishAddsTheNextVersion(t *testing.T) {
	api := schemaAPI(nil)
	out, err := runWith(t, depsWith(inProd(), api), "schema", "publish", "orders", "--file", schemaFileOf(t, "openapi: 3.1.0\n"), "--reference", "a.json=country@1.0.0")
	if err != nil || !strings.Contains(out, "orders 1.1.1, OPENAPI, is published") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	version := api.last("POST").body["firstVersion"].(map[string]any)
	content := version["content"].(map[string]any)
	reference := content["references"].([]any)[0].(map[string]any)
	if version["isDraft"] != false || content["contentType"] != "application/x-yaml" || reference["groupId"] != "bu-1" || reference["name"] != "a.json" {
		t.Fatalf("version = %v", version)
	}
}

func TestSchemaPublishCreatesASchemaOfTheTypeGiven(t *testing.T) {
	api := schemaAPI(nil)
	file := schemaFileOf(t, `{"type":"string"}`)
	if _, err := runWith(t, depsWith(inProd(), api), "schema", "publish", "new", "--file", file); err == nil || !strings.Contains(err.Error(), "--type") {
		t.Fatalf("err = %v", err)
	}
	if _, err := runWith(t, depsWith(inProd(), api), "schema", "publish", "new", "--file", file, "--type", "json", "--label", "domain=sales"); err != nil {
		t.Fatal(err)
	}
	body := api.last("POST").body
	if body["artifactType"] != "JSON" || body["name"] != "new" || body["labels"].(map[string]any)["domain"] != "sales" || body["firstVersion"].(map[string]any)["version"] != "1.0.0" {
		t.Fatalf("body = %v", body)
	}
}

func TestARefusedContentIsNotPublished(t *testing.T) {
	refused := map[string]string{checksPath: `{"valid":false,"problems":[{"description":"The field n has no default value","context":"/fields/1"}]}`}
	for name, args := range map[string][]string{
		"publish":         {"schema", "publish", "orders", "--file", schemaFileOf(t, "{}")},
		"version publish": {"schema", "version", "publish", "orders", "1.1.0"},
	} {
		api := schemaAPI(refused)
		_, err := runWith(t, depsWith(inProd(), api), args...)
		if err == nil || !strings.Contains(err.Error(), "The field n has no default value (/fields/1)") {
			t.Errorf("%s: err = %v", name, err)
		}
		if wrote(api) {
			t.Errorf("%s: something was written", name)
		}
	}
}

func TestSchemaVersionPublishEnablesTheDraft(t *testing.T) {
	api := schemaAPI(nil)
	if _, err := runWith(t, depsWith(inProd(), api), "schema", "version", "publish", "orders", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if call := api.last("PUT"); call.path != schemasPath+"/orders/versions/1.1.0/state" || call.body["state"] != "ENABLED" {
		t.Fatalf("call = %+v", call)
	}
}

func TestSchemaDraftUpdateFollowsTheContentThatWasRead(t *testing.T) {
	api := schemaAPI(nil)
	update := []string{"schema", "draft", "update", "orders", "1.1.0", "--file", schemaFileOf(t, "{}"), "--based-on"}
	if _, err := runWith(t, depsWith(inProd(), api), append(update, "0000")...); err == nil || wrote(api) {
		t.Fatalf("a content saved since was overwritten, err = %v", err)
	}
	if _, err := runWith(t, depsWith(inProd(), api), append(update, fingerprint([]byte("openapi: 3.0.3\n")))...); err != nil {
		t.Fatal(err)
	}
	if body := api.last("PUT").body; body["basedOn"] != 42.0 || body["contentType"] != "application/json" {
		t.Fatalf("body = %v", body)
	}
}

func TestSchemaMetadataSetKeepsWhatIsNotGiven(t *testing.T) {
	api := schemaAPI(nil)
	if _, err := runWith(t, depsWith(inProd(), api), "schema", "metadata", "set", "orders", "--label", "tier=1"); err != nil {
		t.Fatal(err)
	}
	body := api.last("PUT").body
	labels := body["labels"].(map[string]any)
	if body["name"] != "Orders API" || labels["domain"] != "sales" || labels["tier"] != "1" {
		t.Fatalf("body = %v", body)
	}
}

func TestSchemaRulesSetRemovesALevelWithDefault(t *testing.T) {
	api := schemaAPI(nil)
	if _, err := runWith(t, depsWith(inProd(), api), "schema", "rules", "set", "orders", "--validity", "full", "--compatibility", "default"); err != nil {
		t.Fatal(err)
	}
	if put, del := api.last("PUT"), api.last("DELETE"); put.path != schemasPath+"/orders/rules/VALIDITY" || put.body["config"] != "FULL" || del.path != schemasPath+"/orders/rules/COMPATIBILITY" {
		t.Fatalf("put = %+v, delete = %+v", put, del)
	}
}

func TestSchemaCommandsRefuseWhatWouldBreakSomething(t *testing.T) {
	file := schemaFileOf(t, "{}")
	used := map[string]string{"GET " + schemasPath + "/orders/versions/1.0.0/references?direction=inbound": `{"references":[{"groupId":"bu-1","artifactId":"shop","version":"2.0.0"}]}`}
	for name, c := range map[string]struct {
		extra map[string]string
		args  []string
		says  string
	}{
		"create an existing schema":  {nil, []string{"create", "orders", "--type", "OPENAPI", "--file", file}, "rmia schema version create orders"},
		"publish a taken version":    {nil, []string{"publish", "orders", "--file", file, "--version", "1.0.0"}, "already has a version"},
		"publish another type":       {nil, []string{"publish", "orders", "--file", file, "--type", "AVRO"}, "of type OPENAPI"},
		"publish an empty content":   {nil, []string{"publish", "orders", "--file", schemaFileOf(t, " \n")}, "empty"},
		"publish what is published":  {nil, []string{"version", "publish", "orders", "1.0.0"}, "no longer a draft"},
		"write a published content":  {nil, []string{"draft", "update", "orders", "1.0.0", "--file", file}, "no longer changes"},
		"deprecate a draft":          {nil, []string{"version", "state", "orders", "1.1.0", "deprecated"}, "is a draft"},
		"go back to a draft":         {nil, []string{"version", "state", "orders", "1.0.0", "draft"}, "deprecated, disabled or enabled"},
		"disable a used version":     {used, []string{"version", "state", "orders", "1.0.0", "disabled"}, "shop 2.0.0"},
		"delete a used schema":       {used, []string{"delete", "orders", "--yes"}, "shop 2.0.0"},
		"delete a published version": {nil, []string{"delete", "orders", "--version", "1.0.0", "--yes"}, "is published"},
		"delete without agreement":   {nil, []string{"delete", "orders"}, "not confirmed"},
		"an unknown level":           {nil, []string{"rules", "set", "--validity", "STRICT"}, "SYNTAX_ONLY"},
		"an unknown schema":          {nil, []string{"show", "new"}, "rmia schema list"},
	} {
		t.Run(name, func(t *testing.T) {
			api := schemaAPI(c.extra)
			_, err := runWith(t, depsWith(inProd(), api), append([]string{"schema"}, c.args...)...)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("err = %v", err)
			}
			if wrote(api) {
				t.Fatal("something was written")
			}
		})
	}
}
