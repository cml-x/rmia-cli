package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const ordersContract = `openapi: 3.0.2
servers: [{url: "https://api.example.com/{v}/", variables: {v: {default: v1}}}]
paths:
  /orders:
    parameters: [{$ref: "#/components/parameters/Trace"}]
    post:
      operationId: createOrder
      tags: [Order Entry]
      parameters: [{name: channel, in: query, required: true, schema: {type: string, enum: [web, 2]}}]
      requestBody: {required: true, content: {application/json: {}}}
      responses: {201: {description: 'Made: "now"', content: {application/json: {}}}, 400: {content: {application/problem+json: {}}}}
  /orders/{id}:
    get:
      responses: {200: {description: ok}}
components: {parameters: {Trace: {name: X-Trace, in: header, required: true}}}
`

func published(name, version, schemaType, content string, uses ...publishedReference) publishedSchema {
	return publishedSchema{schemaArtifact{ID: name, Type: schemaType}, schemaVersion{Version: version, State: stateEnabled}, content, uses}
}

// apply writes the changes in the folder of a project, as a commit would.
func apply(t *testing.T, root string, changes edit) {
	t.Helper()
	for p, content := range changes {
		file := filepath.Join(root, filepath.FromSlash(p))
		if content == nil {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func serve(t *testing.T, root string, only ...string) (generated, edit) {
	t.Helper()
	contract, err := frozen("OPENAPI", ordersContract)
	if err != nil {
		t.Fatal(err)
	}
	changes := edit{}
	g, err := addRoutes(root, "orders", resourcesFolder+"api/orders.json", contract, only, true, changes)
	if err != nil {
		t.Fatal(err)
	}
	return g, changes
}

func TestAContractGivesOneRoutePerOperationAndTheVerbsThatCallThem(t *testing.T) {
	g, changes := serve(t, t.TempDir())
	if files := slices.Sorted(maps.Keys(changes)); !slices.Equal(files, []string{
		propertiesFile, routesFolder + "order-entry.camel.yaml", routesFolder + "rest-api.camel.yaml", routesFolder + "untagged.camel.yaml",
	}) {
		t.Fatalf("files = %v", files)
	}
	if !slices.Equal(g.added, []string{"createOrder", "get-/orders/{id}"}) {
		t.Fatalf("added = %v", g.added)
	}
	var rest []struct {
		Rest struct {
			Path                    string
			ClientRequestValidation bool
			OpenAPI                 any `json:"openApi"`
			Post                    []struct {
				To                 struct{ URI string }
				Consumes, Produces string
				RouteID            string `json:"routeId"`
				Param              []struct {
					Name, Type      string
					Required        bool
					AllowableValues []struct{ Value string }
				}
				ResponseMessage []struct{ Code, Message string }
			}
		}
	}
	if err := yaml.Unmarshal(changes[routesFolder+"rest-api.camel.yaml"], &rest); err != nil {
		t.Fatal(err)
	}
	r := rest[0].Rest
	post := r.Post[0]
	// Camel does not start on a definition that has a contract and verbs, nor on a route id given twice.
	if r.OpenAPI != nil || post.RouteID != "" {
		t.Errorf("rest = %+v", r)
	}
	if r.Path != "/v1" || !r.ClientRequestValidation || post.To.URI != "direct:createOrder" ||
		post.Consumes != "application/json" || post.Produces != "application/json,application/problem+json" || post.ResponseMessage[0].Message != `Made: "now"` {
		t.Errorf("rest = %+v", r)
	}
	names := []string{}
	for _, p := range post.Param {
		names = append(names, p.Type+" "+p.Name)
	}
	if !slices.Equal(names, []string{"header X-Trace", "query channel", "body body"}) || post.Param[1].AllowableValues[1].Value != "2" {
		t.Errorf("param = %+v", post.Param)
	}
	if properties := string(changes[propertiesFile]); properties != "camel.main.routes-include-pattern = classpath:routes/*.camel.yaml\n" {
		t.Errorf("properties = %q", properties)
	}
}

func TestTheRoutesOfTheProjectAreNotChanged(t *testing.T) {
	root := t.TempDir()
	mine := "# mine\n- route:\n    from:\n      uri: direct:createOrder\n      steps:\n        - log: hi"
	apply(t, root, edit{routesFolder + "order-entry.camel.yaml": []byte(mine), propertiesFile: []byte("a = b")})
	g, changes := serve(t, root)
	if !slices.Equal(g.kept, []string{"createOrder"}) || !slices.Equal(g.added, []string{"get-/orders/{id}"}) {
		t.Fatalf("generated = %+v", g)
	}
	if _, changed := changes[routesFolder+"order-entry.camel.yaml"]; changed {
		t.Fatal("the route of the project was changed")
	}
	if properties := string(changes[propertiesFile]); !strings.HasPrefix(properties, "a = b\n") || !strings.Contains(properties, "classpath:routes/*.camel.yaml,classpath:camel/*") {
		t.Fatalf("properties = %q", properties)
	}
	apply(t, root, changes)
	if g, changes = serve(t, root); len(changes) > 0 || len(g.added) > 0 {
		t.Fatalf("a second call changes %v", changes)
	}
}

func TestTheOperationsAskedForComeOneAfterTheOther(t *testing.T) {
	root := t.TempDir()
	g, changes := serve(t, root, "createOrder")
	if !slices.Equal(g.left, []string{"get-/orders/{id}"}) {
		t.Fatalf("left = %v", g.left)
	}
	apply(t, root, changes)
	before := string(changes[routesFolder+"rest-api.camel.yaml"])
	_, changes = serve(t, root)
	rest := string(changes[routesFolder+"rest-api.camel.yaml"])
	if !strings.HasPrefix(rest, before) || !strings.Contains(rest, `id: "rest-api-2"`) || strings.Count(rest, "direct:createOrder") != 1 {
		t.Fatalf("rest = %s", rest)
	}
}

func TestAContractThatCannotBeServedIsRefused(t *testing.T) {
	for name, content := range map[string]string{
		"Swagger 2":              `{"swagger":"2.0","paths":{"/a":{"get":{}}}}`,
		"no operation":           `{"openapi":"3.0.2","paths":{}}`,
		"an operationId twice":   `{"openapi":"3.0.2","paths":{"/a":{"get":{"operationId":"x"},"put":{"operationId":"x"}}}}`,
		"what is not a contract": `[]`,
	} {
		if _, err := readContract([]byte(content)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func linksOf(t *testing.T, changes edit) map[string]schemaLink {
	t.Helper()
	var links schemaLinks
	if err := json.Unmarshal(changes[linksFile], &links); err != nil {
		t.Fatal(err)
	}
	byFile := map[string]schemaLink{}
	for _, l := range links.Schemas {
		byFile[strings.TrimPrefix(l.File, resourcesFolder)] = l
	}
	return byFile
}

func TestTheCopyOfASchemaComesWithThoseItRefersTo(t *testing.T) {
	root := t.TempDir()
	country := publishedReference{"common/country.json", published("country", "1.0.0", "JSON", `{"type":"string"}`)}
	changes := edit{}
	if _, err := copySchema(root, "bu-1", published("place", "1.0.0", "JSON", "type: object\n", country), changes); err != nil {
		t.Fatal(err)
	}
	links := linksOf(t, changes)
	place := links["schemas/place.json"]
	if place.Schema != "place" || place.Version != "1.0.0" || place.BusinessUnit != "bu-1" || place.Fingerprint != fingerprint([]byte("type: object\n")) ||
		place.FileFingerprint != fingerprint(changes[resourcesFolder+"schemas/place.json"]) || !json.Valid(changes[resourcesFolder+"schemas/place.json"]) {
		t.Fatalf("place = %+v", place)
	}
	if by := links["schemas/common/country.json"].ReferencedBy; len(by) != 1 {
		t.Fatalf("links = %+v", links)
	}
	apply(t, root, changes)

	changes = edit{}
	if _, err := copySchema(root, "bu-1", published("place", "1.1.0", "JSON", `{}`), changes); err != nil {
		t.Fatal(err)
	}
	if content, gone := changes[resourcesFolder+"schemas/common/country.json"]; !gone || content != nil {
		t.Fatal("a schema nothing refers to any more stays in the project")
	}
	if links = linksOf(t, changes); len(links) != 1 || links["schemas/place.json"].Version != "1.1.0" {
		t.Fatalf("links = %+v", links)
	}
}

func TestACopyChangedByHandIsNotReplaced(t *testing.T) {
	root := t.TempDir()
	changes := edit{}
	if _, err := copySchema(root, "bu-1", published("place", "1.0.0", "JSON", `{}`), changes); err != nil {
		t.Fatal(err)
	}
	apply(t, root, changes)
	apply(t, root, edit{resourcesFolder + "schemas/place.json": []byte(`{"mine":true}`)})
	if _, err := copySchema(root, "bu-1", published("place", "1.1.0", "JSON", `{"a":1}`), edit{}); err == nil || !strings.Contains(err.Error(), "changed in the project") {
		t.Fatalf("err = %v", err)
	}
	other := t.TempDir()
	apply(t, other, edit{resourcesFolder + "schemas/place.json": []byte(`{"mine":true}`)})
	if _, err := copySchema(other, "bu-1", published("place", "1.0.0", "JSON", `{}`), edit{}); err == nil {
		t.Fatal("a file of the project was replaced")
	}
}

func TestAReferenceStaysInTheResources(t *testing.T) {
	for _, as := range []string{"../../../../pom.xml", "/etc/passwd", "https://example.com/a.json", "../../application/../../x"} {
		used := publishedReference{as, published("evil", "1.0.0", "JSON", `{}`)}
		if _, err := copySchema(t.TempDir(), "bu-1", published("place", "1.0.0", "JSON", `{}`, used), edit{}); err == nil {
			t.Errorf("%s: accepted", as)
		}
	}
}

func TestADraftIsNotCopied(t *testing.T) {
	api := ordersAPI(schemaAPI(nil).answers)
	_, err := runWith(t, depsWith(inProd(), api), "project", "schema", "link", "orders", "orders", "--version", "1.1.0")
	if err == nil || !strings.Contains(err.Error(), "is a draft") || wrote(api) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoProjectIsCreatedForAContractThatCannotBeServed(t *testing.T) {
	api := ordersAPI(schemaAPI(map[string]string{"TEXT " + schemasPath + "/orders/versions/1.0.0/content": ordersContract}).answers)
	_, err := runWith(t, depsWith(inProd(), api), "project", "from-schema", "shop", "orders", "--operations", "nope")
	if err == nil || !strings.Contains(err.Error(), "createOrder") || wrote(api) {
		t.Fatalf("err = %v", err)
	}
}
