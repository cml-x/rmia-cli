// Package validate finds, in the files of a Camel project, what would keep it from being built or
// started on the platform. It does not check the options of the components: the build does.
package validate

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/cml-x/rmia-cli/internal/pom"
)

const (
	Error   = "error"
	Warning = "warning"

	resources  = "src/main/resources/"
	properties = resources + "application.properties"
	pattern    = "camel.main.routes-include-pattern"
)

// Problem is one thing to correct. Line is 0 when it is about the whole file.
type Problem struct {
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
}

// Known is what the catalog of Camel offers, by name; a nil map is not checked.
type Known struct{ Components, Kamelets map[string]bool }

// Verb is a method and a path the YAML routes serve. An empty method stands for all.
type Verb struct{ Method, Path string }

type Report struct {
	Problems []Problem
	Routes   int
	Serves   []Verb
	// ContractFirst tells a REST definition made from a contract, which Camel checks itself.
	ContractFirst bool
	// OtherSources tells routes in XML or in Java, whose endpoints are not read here.
	OtherSources bool
}

type checker struct {
	Report
	root       string
	files      map[string]bool
	folders    map[string]bool
	known      Known
	kamelets   map[string]bool
	properties string
	// defined are the properties the project gives a value to, and the parameters of its templates.
	defined map[string]bool
	// logs tells a log: endpoint. The log step, more usual, needs no dependency.
	logs bool
}

func (c *checker) add(severity, file string, line int, format string, args ...any) {
	c.Problems = append(c.Problems, Problem{severity, file, line, fmt.Sprintf(format, args...)})
}

// Project checks the project in root.
func Project(root string, known Known) (Report, error) {
	c := &checker{root: root, known: known, files: map[string]bool{}, folders: map[string]bool{}, kamelets: map[string]bool{}, defined: map[string]bool{}}
	var names []string
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			c.folders[rel] = true
			if rel == ".git" || rel == "target" {
				return filepath.SkipDir
			}
			return nil
		}
		c.files[rel] = true
		names = append(names, rel)
		return nil
	})
	if err != nil {
		return Report{}, err
	}

	type source struct {
		name string
		node *yaml.Node
	}
	var routes []source
	unread := false
	for _, name := range names {
		if !strings.HasPrefix(name, resources) && name != pom.File && name != pom.Manifest && !strings.HasPrefix(name, "src/main/java/") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return Report{}, err
		}
		switch path.Ext(name) {
		case ".yaml", ".yml":
			nodes, line, message := parseYAML(data)
			if message != "" {
				unread = true
				c.add(Error, name, line, "This YAML cannot be read: %s", message)
			}
			if base, ok := strings.CutSuffix(path.Base(name), ".kamelet.yaml"); ok {
				c.kamelets[base] = true
			}
			for _, node := range nodes {
				if strings.HasPrefix(path.Base(name), "application") {
					c.define(node, "")
				}
				if isRoutes(node) {
					routes = append(routes, source{name, node})
				}
			}
		case ".json":
			if line, message := checkJSON(data); message != "" {
				c.add(Error, name, line, "This JSON cannot be read: %s", message)
			}
		case ".xml":
			if line, message := checkXML(data); message != "" {
				c.add(Error, name, line, "This XML cannot be read: %s", message)
			}
			if bytes.Contains(data, []byte("<route")) {
				c.OtherSources = true
			}
		case ".java":
			c.OtherSources = c.OtherSources || bytes.Contains(data, []byte("RouteBuilder"))
		}
		if path.Ext(name) == ".properties" {
			for _, m := range propertyLine.FindAllStringSubmatch(string(data), -1) {
				c.defined[profile.ReplaceAllString(m[1], "")] = true
			}
		}
		if name == properties {
			c.properties = string(data)
		}
	}

	for _, r := range routes {
		c.templates(r.node)
	}
	for _, r := range routes {
		c.Routes++
		c.walk(r.name, r.node, "", false)
	}
	c.loaded(func(yield func(string)) {
		for _, r := range routes {
			yield(r.name)
		}
	})
	if c.Routes == 0 && !c.OtherSources && !unread {
		c.add(Error, resources, 0, "The project has no route: nothing would run")
	}
	if err := c.dependencies(); err != nil {
		return Report{}, err
	}
	slices.SortStableFunc(c.Problems, func(a, b Problem) int {
		if a.Severity != b.Severity {
			return strings.Compare(a.Severity, b.Severity)
		}
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		return a.Line - b.Line
	})
	c.Problems = slices.Compact(c.Problems)
	return c.Report, nil
}

var atLine = regexp.MustCompile(`line (\d+): (.*)`)

func parseYAML(data []byte) (nodes []*yaml.Node, line int, message string) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return nodes, 0, ""
		}
		if err == nil {
			// Only decoding finds a key given twice, which Camel refuses.
			var whole any
			err = doc.Decode(&whole)
		}
		if err != nil {
			if m := atLine.FindStringSubmatch(err.Error()); m != nil {
				line, _ = strconv.Atoi(m[1])
				if strings.HasPrefix(m[2], "did not find expected") {
					// The parser gives the start of the block, and not where it goes wrong.
					return nodes, line, m[2] + ", in the block that starts at this line"
				}
				return nodes, line, m[2]
			}
			return nodes, 0, strings.TrimPrefix(err.Error(), "yaml: ")
		}
		if len(doc.Content) > 0 {
			nodes = append(nodes, doc.Content[0])
		}
	}
}

func checkJSON(data []byte) (int, string) {
	var whole any
	err := json.Unmarshal(data, &whole)
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return 1 + bytes.Count(data[:min(int(syntax.Offset), len(data))], []byte("\n")), syntax.Error()
	}
	if err != nil {
		return 0, err.Error()
	}
	return 0, ""
}

func checkXML(data []byte) (int, string) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	for {
		_, err := dec.Token()
		var syntax *xml.SyntaxError
		switch {
		case errors.Is(err, io.EOF):
			return 0, ""
		case errors.As(err, &syntax):
			return syntax.Line, syntax.Msg
		case err != nil:
			return 0, err.Error()
		}
	}
}

// routeKeys are what a file of the YAML DSL has at its top.
var routeKeys = []string{
	"route", "from", "rest", "restConfiguration", "rest-configuration", "routeConfiguration", "route-configuration",
	"routeTemplate", "route-template", "templatedRoute", "templated-route", "beans", "onException", "on-exception",
	"errorHandler", "error-handler", "intercept", "interceptFrom", "interceptSendToEndpoint", "onCompletion",
}

func isRoutes(node *yaml.Node) bool {
	if node.Kind != yaml.SequenceNode {
		return false
	}
	for _, item := range node.Content {
		if item.Kind == yaml.MappingNode && len(item.Content) > 0 && slices.Contains(routeKeys, item.Content[0].Value) {
			return true
		}
	}
	return false
}

func child(node *yaml.Node, names ...string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if slices.Contains(names, node.Content[i].Value) {
			return node.Content[i+1]
		}
	}
	return nil
}

func textOf(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}
	return strings.TrimSpace(node.Value)
}

// templates notes the route templates, which a kamelet: endpoint can name too.
func (c *checker) templates(node *yaml.Node) {
	for _, item := range node.Content {
		template := child(item, "routeTemplate", "route-template")
		if id := textOf(child(template, "id")); id != "" {
			c.kamelets[id] = true
		}
		if parameters := child(template, "parameters"); parameters != nil {
			for _, p := range parameters.Content {
				c.defined[textOf(child(p, "name"))] = true
			}
		}
	}
}

// endpointKeys take the address of an endpoint as their text.
var endpointKeys = []string{"from", "to", "toD", "to-d", "wireTap", "wire-tap", "uri", "deadLetterUri", "dead-letter-uri"}

func (c *checker) walk(file string, node *yaml.Node, key string, inParameters bool) {
	switch node.Kind {
	case yaml.SequenceNode:
		for _, item := range node.Content {
			c.walk(file, item, "", inParameters)
		}
	case yaml.ScalarNode:
		c.classpath(file, node.Line, node.Value)
		c.placeholders(file, node.Line, node.Value)
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			name, value := node.Content[i].Value, node.Content[i+1]
			switch {
			case inParameters:
			case slices.Contains(endpointKeys, name) && value.Kind == yaml.ScalarNode:
				var parameters *yaml.Node
				if name == "uri" {
					parameters = child(node, "parameters")
				}
				c.endpoint(file, value.Line, textOf(value), parameters, key == "from" || name == "from")
			case name == "kamelet":
				if kamelet := textOf(value) + textOf(child(value, "name")); kamelet != "" {
					c.kamelet(file, value.Line, kamelet)
				}
			case name == "rest":
				c.rest(file, value)
			}
			c.walk(file, value, name, inParameters || name == "parameters")
		}
	}
}

var (
	propertyLine = regexp.MustCompile(`(?m)^[ \t]*([^#!\s=:][^\s=:]*)[ \t]*[=:]`)
	profile      = regexp.MustCompile(`^%[^.]+\.`)
	// A name with a colon has a default value, or is read elsewhere, as {{env:NAME}}; one that
	// starts with ? is optional.
	placeholder = regexp.MustCompile(`\{\{!?([^{}:?!\s]+)\}\}`)
)

// define notes the properties of a YAML file of settings, by their whole name.
func (c *checker) define(node *yaml.Node, prefix string) {
	if node.Kind != yaml.MappingNode {
		c.defined[strings.TrimSuffix(prefix, ".")] = true
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name := node.Content[i].Value
		if prefix == "" && strings.HasPrefix(name, "%") {
			c.define(node.Content[i+1], "")
			continue
		}
		c.define(node.Content[i+1], prefix+name+".")
	}
}

// placeholders is a warning only: the environment can give a property the project does not have.
func (c *checker) placeholders(file string, line int, text string) {
	for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
		name := m[1]
		if c.defined[name] || strings.HasPrefix(name, "quarkus.") || strings.HasPrefix(name, "camel.") {
			continue
		}
		c.add(Warning, file, line, "The property %s has no value in the project: the routes do not start unless the environment gives it one", name)
	}
}

func dynamic(text string) bool { return strings.Contains(text, "{{") || strings.Contains(text, "${") }

func (c *checker) endpoint(file string, line int, uri string, parameters *yaml.Node, consumes bool) {
	address, options, _ := strings.Cut(uri, "?")
	scheme, rest, _ := strings.Cut(address, ":")
	if scheme == "" || dynamic(scheme) {
		return
	}
	rest = strings.TrimLeft(rest, "/")
	if c.known.Components != nil && !c.known.Components[scheme] && !pom.KnowsComponent(scheme) {
		severity := Error
		if c.OtherSources {
			severity = Warning // Java code can add its own.
		}
		c.add(severity, file, line, "The component %s is not in the catalog of Camel", scheme)
		return
	}
	c.logs = c.logs || scheme == "log"
	switch {
	case scheme == "kamelet":
		if name := orText(rest, textOf(child(parameters, "templateId"))); name != "" {
			name, _, _ = strings.Cut(name, "/")
			c.kamelet(file, line, name)
		}
	case scheme == "platform-http" && consumes:
		method := orText(textOf(child(parameters, "httpMethodRestrict")), optionOf(options, "httpMethodRestrict"))
		for _, m := range strings.Split(method, ",") {
			c.Serves = append(c.Serves, Verb{strings.ToLower(strings.TrimSpace(m)), orText(rest, textOf(child(parameters, "path")))})
		}
	case resourceOption[scheme] != "":
		if options != "" && strings.Contains(options, "FromHeader=true") || textOf(child(parameters, "allowTemplateFromHeader")) == "true" {
			return
		}
		c.resource(file, line, orText(rest, textOf(child(parameters, resourceOption[scheme]))))
	}
}

func orText(value, other string) string {
	if value == "" {
		return other
	}
	return value
}

func optionOf(options, name string) string {
	for _, o := range strings.Split(options, "&") {
		if key, value, _ := strings.Cut(o, "="); key == name {
			return value
		}
	}
	return ""
}

func (c *checker) kamelet(file string, line int, name string) {
	if c.known.Kamelets == nil || dynamic(name) || name == "source" || name == "sink" || c.known.Kamelets[name] || c.kamelets[name] {
		return
	}
	c.add(Error, file, line, "The kamelet %s is neither in the catalog nor in the project", name)
}

// resourceOption are the components whose address is a file, with the option that names it.
var resourceOption = map[string]string{
	"chunk": "resourceUri", "flatpack": "resourceUri", "freemarker": "resourceUri", "jolt": "resourceUri",
	"jslt": "resourceUri", "json-patch": "resourceUri", "json-validator": "resourceUri", "jsonata": "resourceUri",
	"mustache": "resourceUri", "mvel": "resourceUri", "qute": "resourceUri", "string-template": "resourceUri",
	"validator": "resourceUri", "velocity": "resourceUri", "xj": "resourceUri", "xquery": "resourceUri",
	"xslt": "resourceUri", "xslt-saxon": "resourceUri", "rest-openapi": "specificationUri",
}

var otherPlace = regexp.MustCompile(`^[a-z][a-z0-9+.-]*:`)

// resource checks a file read from the classpath. One given as classpath: is found by classpath.
func (c *checker) resource(file string, line int, name string) {
	name, _, _ = strings.Cut(name, "#")
	if name == "" || dynamic(name) || otherPlace.MatchString(name) {
		return
	}
	c.present(file, line, name)
}

func (c *checker) present(file string, line int, name string) {
	name = strings.Trim(name, "/")
	if at := path.Join(resources, name); !c.files[at] && !c.folders[at] && !strings.HasPrefix(name, "org/apache/") {
		c.add(Error, file, line, "The file %s is not in %s", name, strings.TrimSuffix(resources, "/"))
	}
}

var onClasspath = regexp.MustCompile("classpath:([^\\s?#&\"'`,;)}\\]]+)")

func (c *checker) classpath(file string, line int, text string) {
	for _, m := range onClasspath.FindAllStringSubmatch(text, -1) {
		if !strings.ContainsAny(m[1], "*{$") {
			c.present(file, line, m[1])
		}
	}
}

func (c *checker) rest(file string, node *yaml.Node) {
	definitions := []*yaml.Node{node}
	if node.Kind == yaml.SequenceNode {
		definitions = node.Content
	}
	for _, d := range definitions {
		if contract := child(d, "openApi", "open-api"); contract != nil {
			c.ContractFirst = true
			if specification := child(contract, "specification"); specification != nil {
				c.resource(file, specification.Line, textOf(specification))
			}
		}
		base := textOf(child(d, "path"))
		for _, method := range []string{"get", "post", "put", "delete", "patch", "head"} {
			verbs := child(d, method)
			if verbs == nil {
				continue
			}
			each := []*yaml.Node{verbs}
			if verbs.Kind == yaml.SequenceNode {
				each = verbs.Content
			}
			for _, verb := range each {
				c.Serves = append(c.Serves, Verb{method, path.Join("/", base, textOf(child(verb, "path")))})
			}
		}
	}
}

// loaded checks that the files of routes are among those Camel loads: those the property names,
// and those of camel/, camel-rest/ and camel-template/, which the runtime finds by itself.
func (c *checker) loaded(names func(yield func(string))) {
	value, at := "", 0
	for i, line := range strings.Split(c.properties, "\n") {
		key, v, _ := strings.Cut(line, "=")
		if key = strings.TrimSpace(key); strings.HasPrefix(key, "#") {
			continue
		}
		if key == pattern {
			value, at = strings.TrimSpace(v), i+1
			continue
		}
		c.classpath(properties, i+1, v)
	}
	if dynamic(value) {
		return
	}
	included := []*regexp.Regexp{glob("camel/*"), glob("camel-rest/*"), glob("camel-template/*")}
	for _, p := range strings.Split(value, ",") {
		if p = strings.TrimPrefix(strings.TrimSpace(p), "classpath:"); p != "" {
			included = append(included, glob(p))
		}
	}
	names(func(name string) {
		inside := strings.TrimPrefix(name, resources)
		if !strings.HasPrefix(name, resources) || slices.ContainsFunc(included, func(re *regexp.Regexp) bool { return re.MatchString(inside) }) ||
			strings.HasSuffix(name, ".kamelet.yaml") {
			return
		}
		if at > 0 {
			c.add(Warning, name, 0, "The routes of this file are not loaded: %s, in line %d of %s, does not name it", pattern, at, properties)
		} else {
			c.add(Warning, name, 0, "The routes of this file are not loaded: name it with %s in %s", pattern, properties)
		}
	})
}

// glob reads a pattern as Camel does: * stays within a folder, ** goes through them.
func glob(p string) *regexp.Regexp {
	re := regexp.QuoteMeta(strings.TrimLeft(p, "/"))
	re = strings.NewReplacer(`\*\*/`, `(?:.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`, `\?`, `[^/]`).Replace(re)
	return regexp.MustCompile("^" + re + "$")
}

func (c *checker) dependencies() error {
	if !c.files[pom.File] {
		c.add(Error, pom.File, 0, "The project has no %s, and is not built without one: rmia project write with --regenerate-pom makes it", pom.File)
		return nil
	}
	for _, p := range c.Problems {
		if p.File == pom.File || p.File == pom.Manifest {
			return nil
		}
	}
	missing, err := pom.Lacks(c.root)
	if err != nil {
		return err
	}
	for _, d := range missing.Dependencies {
		switch {
		case strings.HasSuffix(d.ID, ":camel-quarkus-log") && !c.logs && !c.OtherSources:
		case d.From == pom.Manifest:
			c.add(Warning, pom.File, 0, "%s is declared in %s and is not in %s: rmia project write with --regenerate-pom adds it", d.ID, pom.Manifest, pom.File)
		case missing.Elsewhere:
			c.add(Warning, pom.File, 0, "%s is not in %s, and %s needs it: check that another dependency or a parent brings it", d.ID, pom.File, d.From)
		default:
			c.add(Error, pom.File, 0, "%s is not in %s, and %s needs it: rmia project write with --regenerate-pom adds it", d.ID, pom.File, d.From)
		}
	}
	if len(missing.Telemetry) > 0 {
		c.add(Warning, pom.File, 0, "The integration would send no metrics or no traces to RMIA Observe, for want of %s", strings.Join(missing.Telemetry, ", "))
	}
	if missing.Health {
		c.add(Warning, pom.File, 0, "The integration would not answer the health checks of the platform, and its deployment would fail: add camel:observability-services to the dependencies of %s, then rmia project write with --regenerate-pom", pom.Manifest)
	}
	return nil
}
