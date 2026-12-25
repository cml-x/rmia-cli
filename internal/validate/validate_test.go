package validate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/pom"
)

const route = "- route:\n    from:\n      uri: timer:tick\n      steps:\n"

var known = Known{
	Components: map[string]bool{"timer": true, "direct": true, "jsonata": true, "kamelet": true, "platform-http": true},
	Kamelets:   map[string]bool{"log-sink": true},
}

// project writes a project that has nothing to correct, changed by files; "" removes one.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	all := map[string]string{
		"src/main/resources/routes/orders.camel.yaml": route + "        - log: hello\n",
		"src/main/resources/application.properties":   "camel.main.routes-include-pattern = classpath:routes/*.camel.yaml\n",
	}
	for name, content := range files {
		all[name] = content
	}
	for name, content := range all {
		if content == "" {
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, given := files[pom.File]; !given {
		res, err := pom.Regenerate(root, "acme", "orders", false)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, pom.File), res.Content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestProblems(t *testing.T) {
	const orders = "src/main/resources/routes/orders.camel.yaml"
	step := func(text string) map[string]string { return map[string]string{orders: route + text} }
	for name, tc := range map[string]struct {
		files              map[string]string
		severity, file, is string
		line               int
	}{
		"nothing to correct":        {},
		"a YAML badly indented":     {step("        - log: a\n       - log: b\n"), Error, orders, "in the block that starts", 2},
		"a key given twice":         {step("        - log: a\n          log: b\n"), Error, orders, "already defined", 6},
		"a JSON cut short":          {map[string]string{"src/main/resources/a.json": "{\n\"a\": 1,\n}"}, Error, "src/main/resources/a.json", "cannot be read", 3},
		"an unknown component":      {step("        - to: kafkaa:orders\n"), Error, orders, "component kafkaa", 5},
		"a component of the build":  {files: step("        - to: kafka:orders\n")},
		"a dynamic component":       {files: step("        - toD: \"{{target:direct}}:orders\"\n")},
		"an option is not a step":   {files: step("        - to:\n            uri: direct:a\n            parameters:\n              to: nowhere:x\n")},
		"an unknown kamelet":        {step("        - to: kamelet:nope-sink?a=b\n"), Error, orders, "kamelet nope-sink", 5},
		"a kamelet of the catalog":  {files: step("        - to: kamelet:log-sink\n")},
		"a file that is missing":    {step("        - to: jsonata:map.jsonata?inputType=JsonString\n"), Error, orders, "map.jsonata", 5},
		"a file named as an option": {step("        - to:\n            uri: jsonata\n            parameters:\n              resourceUri: map.jsonata\n"), Error, orders, "map.jsonata", 6},
		"a file named in full":      {step("        - setBody:\n            constant: resource:classpath:body.txt\n"), Error, orders, "body.txt", 6},
		"a file elsewhere":          {files: step("        - to: jsonata:file:/etc/map.jsonata\n")},
		"a contract that is missing": {map[string]string{orders: "- rest:\n    openApi:\n      specification: api.json\n"},
			Error, orders, "api.json", 3},
		"routes not loaded":          {map[string]string{"src/main/resources/other/b.camel.yaml": route + "        - log: a\n"}, Warning, "src/main/resources/other/b.camel.yaml", "in line 1", 0},
		"routes the runtime finds":   {files: map[string]string{"src/main/resources/camel/b.camel.yaml": route + "        - log: a\n"}},
		"a YAML that is not routes":  {files: map[string]string{"src/main/resources/api/a.yaml": "openapi: 3.0.3\n"}},
		"a property without a value": {step("        - log: \"{{erp.url}}\"\n"), Warning, orders, "property erp.url has no value", 5},
		"a property with a value": {files: map[string]string{orders: route + "        - log: \"{{erp.url}} {{erp.key}} {{shop.name}}\"\n",
			"src/main/resources/application.properties": "camel.main.routes-include-pattern = classpath:routes/*.camel.yaml\n%prod.erp.url = http://erp\nerp.key: a\n",
			"src/main/resources/application.yaml":       "shop:\n  name: north\n"}},
		"a property that can be absent": {files: step("        - log: \"{{erp.url:none}} {{?erp.key}} {{env:ERP}} {{quarkus.http.port}} {{\"\n")},
		"the parameter of a template":   {files: map[string]string{orders: "- routeTemplate:\n    id: copy\n    parameters:\n      - name: target\n    from:\n      uri: timer:tick\n      steps:\n        - log: \"{{target}}\"\n"}},
		"no route":                      {map[string]string{orders: ""}, Error, "src/main/resources/", "no route", 0},
		"no pom.xml":                    {map[string]string{pom.File: ""}, Error, pom.File, "has no pom.xml", 0},
		"a pom.xml cut short":           {map[string]string{pom.File: "<project>\n<a>"}, Error, pom.File, "cannot be read", 2},
		"a pattern that is a comment":   {map[string]string{"src/main/resources/application.properties": "#camel.main.routes-include-pattern = classpath:routes/*\n"}, Warning, orders, "name it with", 0},
	} {
		t.Run(name, func(t *testing.T) {
			report, err := Project(project(t, tc.files), known)
			if err != nil {
				t.Fatal(err)
			}
			if tc.is == "" {
				if len(report.Problems) != 0 {
					t.Fatalf("%+v", report.Problems)
				}
				return
			}
			if len(report.Problems) != 1 {
				t.Fatalf("%+v", report.Problems)
			}
			if p := report.Problems[0]; p.Severity != tc.severity || p.File != tc.file || p.Line != tc.line || !strings.Contains(p.Message, tc.is) {
				t.Fatalf("%+v", p)
			}
		})
	}
}

func TestWhatThePomLacks(t *testing.T) {
	const bare = "<project><dependencies></dependencies></project>"
	of := func(files map[string]string) (errs, warnings string) {
		files["src/main/resources/routes/orders.camel.yaml"] = route + "        - to: direct:a\n        - log: a\n"
		report, err := Project(project(t, files), known)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range report.Problems {
			if p.Severity == Error {
				errs += p.Message + "\n"
			} else {
				warnings += p.Message + "\n"
			}
		}
		return errs, warnings
	}
	errs, warnings := of(map[string]string{pom.File: bare})
	if !strings.Contains(errs, "camel-quarkus-direct is not in pom.xml, and src/main/resources/routes/orders") || strings.Contains(errs, "camel-quarkus-log") {
		t.Error(errs)
	}
	if !strings.Contains(warnings, "no metrics or no traces") {
		t.Error(warnings)
	}
	if !strings.Contains(warnings, "health checks") {
		t.Error(warnings)
	}
	errs, warnings = of(map[string]string{pom.File: bare, pom.Manifest: `{"dependencies": ["camel:observability-services"]}`})
	if strings.Contains(warnings, "health checks") || !strings.Contains(warnings, "observability-services is declared in .camel.json") {
		t.Errorf("declared, it is told once: %s %s", errs, warnings)
	}
	errs, warnings = of(map[string]string{pom.File: bare, pom.Manifest: `{"generatePom": false}`})
	if errs != "" || !strings.Contains(warnings, "camel-quarkus-direct") {
		t.Errorf("a pom.xml kept by hand: %s %s", errs, warnings)
	}
	errs, warnings = of(map[string]string{pom.File: bare, pom.Manifest: `{"dependencies": ["camel:micrometer"]}`})
	if strings.Contains(errs, "micrometer") || !strings.Contains(warnings, "camel-quarkus-micrometer is declared in .camel.json") {
		t.Errorf("a dependency declared: %s %s", errs, warnings)
	}
}

func TestWhatTheRoutesServe(t *testing.T) {
	report, err := Project(project(t, map[string]string{"src/main/resources/routes/orders.camel.yaml": `- rest:
    path: /api
    get:
      - path: /orders/{id}
        to: direct:a
- from:
    uri: platform-http:/health?httpMethodRestrict=GET,HEAD
    steps: []
`}), known)
	if err != nil {
		t.Fatal(err)
	}
	want := []Verb{{"get", "/api/orders/{id}"}, {"get", "health"}, {"head", "health"}}
	if len(report.Serves) != len(want) {
		t.Fatalf("%+v", report.Serves)
	}
	for i := range want {
		if report.Serves[i] != want[i] {
			t.Errorf("%+v", report.Serves[i])
		}
	}
}
