package pom

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func regenerate(t *testing.T, root string, prune bool) Result {
	t.Helper()
	res, err := Regenerate(root, "acme", "orders", prune)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

const csvRoute = `- route:
    from:
      uri: timer:tick
      steps:
        - unmarshal:
            csv: {}
        - choice:
            when:
              - jsonpath: $.id
                steps:
                  - to: kafka:{{topic}}
        - log: ${body}
`

func quarkus(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = quarkusGroup + ":camel-quarkus-" + n
	}
	return out
}

func TestRoutesGiveTheDependencies(t *testing.T) {
	c, err := loadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, source string
		want         []string
	}{
		{"r.yaml", csvRoute, quarkus("timer", "csv", "jsonpath", "kafka", "log", "yaml-dsl")},
		{"rest.yaml", "- rest:\n    openApi:\n      specification: api.json\n", quarkus("rest", "platform-http", "rest-openapi", "yaml-dsl")},
		{"gson.yaml", "- from:\n    uri: direct:a\n    steps:\n      - marshal:\n          json:\n            library: Gson\n", quarkus("direct", "gson")},
		{"r.xml", `<routes><route><from uri="timer:t"/><unmarshal><csv/></unmarshal><kamelet name="my-sink"/></route></routes>`, quarkus("timer", "csv", "kamelet", "xml-io-dsl")},
		{"R.java", `from("timer:t").unmarshal().csv().filter(xpath("/a")).to("kafka:x");`, quarkus("timer", "csv", "xpath", "kafka", "java-joor-dsl")},
	} {
		got, _ := c.inspect(tc.name, tc.source)
		for _, want := range tc.want {
			if !slices.Contains(got, want) {
				t.Errorf("%s lacks %s: %v", tc.name, want, got)
			}
		}
	}
	options := "- from:\n    uri: kamelet:source\n    parameters:\n      log: true\n      jsonpath: x\n"
	got, _ := c.inspect("options.yaml", options)
	for _, not := range quarkus("log", "jsonpath") {
		if slices.Contains(got, not) {
			t.Errorf("an option of an endpoint is not a step: %s", not)
		}
	}
}

// The catalog is that of the version the projects are built with: an older one leaves out the
// components that came since, and names some that are gone.
func TestCatalogIsTheOneOfTheTemplate(t *testing.T) {
	versions := regexp.MustCompile(`(?s)<groupId>io\.quarkus[^<]*</groupId>\s*<artifactId>[^<]+</artifactId>\s*<version>(\d+\.\d+\.\d+)</version>`).FindAllStringSubmatch(template, -1)
	for _, v := range versions {
		if !strings.Contains(string(catalogYAML), "camel.apache.org/runtime.version: "+v[1]+"\n") {
			t.Errorf("the template is built with %s, the catalog is another one", v[1])
		}
	}
	if len(versions) == 0 {
		t.Error("the template names no version")
	}
	for _, scheme := range []string{"ai-tool", "openai", "kafka"} {
		if !KnowsComponent(scheme) {
			t.Errorf("%s is not known", scheme)
		}
	}
}

func TestRegenerateNamesUnknownComponents(t *testing.T) {
	root := t.TempDir()
	routes := filepath.Join(root, "src", "main", "resources", "routes")
	if err := os.MkdirAll(routes, 0o755); err != nil {
		t.Fatal(err)
	}
	source := "- from:\n    uri: ai-tool:status\n    steps:\n      - to: acme-queue:out\n      - to: \"{{target}}\"\n"
	if err := os.WriteFile(filepath.Join(routes, "a.camel.yaml"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Regenerate(root, "acme", "orders", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"acme-queue (src/main/resources/routes/a.camel.yaml)"}; !slices.Equal(res.Unknown, want) {
		t.Errorf("unknown: %v", res.Unknown)
	}
	if !strings.Contains(string(res.Content), "camel-quarkus-ai-tool") {
		t.Error("the pom.xml lacks camel-quarkus-ai-tool")
	}
}

const ownPom = `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <properties>
    <maven.compiler.release>21</maven.compiler.release>
  </properties>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>org.apache.camel.quarkus</groupId>
        <artifactId>camel-quarkus-ftp</artifactId>
      </dependency>
    </dependencies>
  </dependencyManagement>
  <dependencies>
    <!-- the driver -->
    <dependency>
      <groupId>io.quarkus</groupId>
      <artifactId>quarkus-jdbc-postgresql</artifactId>
    </dependency>
    <dependency>
      <groupId>org.apache.camel.quarkus</groupId>
      <artifactId>camel-quarkus-timer</artifactId>
    </dependency>
    <dependency>
      <groupId>org.apache.camel.quarkus</groupId>
      <artifactId>camel-quarkus-ftp</artifactId>
    </dependency>
    <dependency>
      <groupId>org.apache.camel.quarkus</groupId>
      <artifactId>camel-quarkus-junit</artifactId>
      <scope>test</scope>
    </dependency>
  </dependencies>
  <profiles/>
</project>
`

func TestOnlyTheDependenciesOfAPomChange(t *testing.T) {
	for _, newline := range []string{"\n", "\r\n"} {
		before := strings.ReplaceAll(ownPom, "\n", newline)
		root := project(t, map[string]string{Manifest: "{}", File: before, "src/main/resources/routes/r.camel.yaml": csvRoute})
		kept := regenerate(t, root, false)
		if !slices.Equal(kept.Unused, quarkus("ftp")) || strings.Count(string(kept.Content), "camel-quarkus-ftp") != 2 {
			t.Fatalf("without prune, ftp stays: %v", kept.Unused)
		}
		res := regenerate(t, root, true)
		if !slices.Equal(res.Unused, quarkus("ftp")) {
			t.Fatalf("unused %v", res.Unused)
		}
		if !slices.Equal(res.Added, quarkus("csv", "jsonpath", "kafka", "log", "yaml-dsl")) {
			t.Fatalf("added %v", res.Added)
		}
		entry := func(name, indent string) string {
			return strings.ReplaceAll(indent+"<dependency>\n"+indent+"  <groupId>org.apache.camel.quarkus</groupId>\n"+
				indent+"  <artifactId>camel-quarkus-"+name+"</artifactId>\n"+indent+"</dependency>\n", "\n", newline)
		}
		want := strings.Replace(before, entry("ftp", "    "), "", 1)
		var entries string
		for _, name := range []string{"csv", "jsonpath", "kafka", "log", "yaml-dsl"} {
			entries += entry(name, "    ")
		}
		want = strings.Replace(want, "  </dependencies>"+newline+"  <profiles/>", entries+"  </dependencies>"+newline+"  <profiles/>", 1)
		if string(res.Content) != want {
			t.Fatalf("got\n%s\nwant\n%s", res.Content, want)
		}

		if err := os.WriteFile(filepath.Join(root, File), res.Content, 0o644); err != nil {
			t.Fatal(err)
		}
		if again := regenerate(t, root, true); again.Changed || len(again.Added)+len(again.Unused) > 0 {
			t.Fatalf("a second run changes it again: %+v", again)
		}
	}
}

func TestAPomWithoutDependencies(t *testing.T) {
	for _, body := range []string{"  <dependencies/>\n", "  <dependencies>\n  </dependencies>\n", ""} {
		root := project(t, map[string]string{
			Manifest:                   "{}",
			File:                       "<project>\n" + body + "  <build>\n  </build>\n</project>\n",
			"src/main/resources/r.xml": "<routes/>",
		})
		want := "<project>\n  <dependencies>\n    <dependency>\n      <groupId>org.apache.camel.quarkus</groupId>\n" +
			"      <artifactId>camel-quarkus-xml-io-dsl</artifactId>\n    </dependency>\n  </dependencies>\n  <build>\n  </build>\n</project>\n"
		if got := string(regenerate(t, root, false).Content); got != want {
			t.Errorf("%q gives\n%s", body, got)
		}
	}
}

func TestAPomIsMadeWhenThereIsNone(t *testing.T) {
	root := project(t, map[string]string{
		".camel.json":                 `{"generatePom": true, "dependencies": ["camel:micrometer", "mvn:com.acme:driver:1.2", "bom:a:b:1"]}`,
		"src/main/resources/r.yaml":   csvRoute,
		"src/main/resources/data.csv": "a,b",
	})
	res := regenerate(t, root, false)
	got := string(res.Content)
	for _, want := range []string{"<groupId>acme</groupId>", "<artifactId>orders</artifactId>", "camel-quarkus-micrometer", "<version>1.2</version>", "camel-quarkus-csv", "quarkus-camel-bom"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %s", want)
		}
	}
	if strings.Contains(got, "{{") || !slices.Equal(res.Ignored, []string{"bom:a:b:1"}) {
		t.Errorf("ignored %v in\n%s", res.Ignored, got)
	}
}

func TestAProjectThatKeepsItsPom(t *testing.T) {
	root := project(t, map[string]string{".camel.json": `{"generatePom": false}`, File: ownPom})
	if _, err := Regenerate(root, "acme", "orders", true); !errors.Is(err, ErrOwnPom) {
		t.Fatalf("err = %v", err)
	}
}

func TestAProjectWithoutManifestGetsTheOneOfThePlatform(t *testing.T) {
	root := project(t, map[string]string{"src/main/resources/r.yaml": csvRoute})
	res := regenerate(t, root, false)
	for _, want := range []string{"camel-quarkus-opentelemetry2", "camel-quarkus-micrometer", "quarkus-micrometer-opentelemetry", "quarkus-logging-json", "camel-quarkus-observability-services", "camel-quarkus-csv"} {
		if !strings.Contains(string(res.Content), "<artifactId>"+want+"</artifactId>") {
			t.Errorf("%s is missing", want)
		}
	}
	if !strings.Contains(string(res.Manifest), `"name": "orders"`) || len(res.Ignored) > 0 {
		t.Fatalf("manifest = %s, ignored = %v", res.Manifest, res.Ignored)
	}
	// Once written, it stays the one of the project.
	root = project(t, map[string]string{Manifest: string(res.Manifest), File: string(res.Content), "src/main/resources/r.yaml": csvRoute})
	if again := regenerate(t, root, true); again.Changed || again.Manifest != nil {
		t.Fatalf("a second call changes the project: %+v", again.Added)
	}
	if own := regenerate(t, project(t, map[string]string{Manifest: `{"dependencies": []}`}), false); own.Manifest != nil || strings.Contains(string(own.Content), "opentelemetry") {
		t.Fatal("the manifest of a project was not followed")
	}
}
