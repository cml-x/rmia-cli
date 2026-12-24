package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/cml-x/rmia-cli/internal/pom"
)

// The routes of an OpenAPI contract, with the names and the files of the integration editor: a
// REST definition with one verb per operation, and for each a route that starts from
// direct:<operationId>, in one file per tag. Two things the editor writes are left out, for Camel
// refuses to start with them: the contract named beside the verbs, and the id of the route
// repeated on its verb.

const (
	routesFolder   = resourcesFolder + "routes/"
	restTag        = "rest-api"
	propertiesFile = resourcesFolder + "application.properties"
	routesPattern  = "camel.main.routes-include-pattern"
	blankTemplate  = "camelx.io/blank"
)

type apiOperation struct {
	id, method, path, tag string
	verb                  yamlFields
}

// apiMethods are the verbs of the REST DSL, in the order of the editor.
var apiMethods = []string{"get", "post", "put", "delete", "patch", "head"}

// apiContract is what is served of an OpenAPI contract; base is the path of its first server.
type apiContract struct {
	base       string
	operations []apiOperation
}

func (c apiContract) ids() []string {
	ids := make([]string, len(c.operations))
	for i, o := range c.operations {
		ids[i] = o.id
	}
	return ids
}

func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// readContract reads an OpenAPI 3 contract in JSON.
func readContract(content []byte) (apiContract, error) {
	var c apiContract
	var doc map[string]any
	if err := json.Unmarshal(content, &doc); err != nil {
		return c, fmt.Errorf("the contract cannot be read: %w", err)
	}
	if !strings.HasPrefix(str(doc["openapi"]), "3.") {
		return c, errors.New("the routes are made from an OpenAPI 3 contract: convert this one, then publish it as a new version")
	}
	if servers := list(doc["servers"]); len(servers) > 0 {
		c.base = basePath(object(servers[0]))
	}
	paths := object(doc["paths"])
	seen := map[string]string{}
	for _, p := range sortedKeys(paths) {
		item := object(resolve(doc, paths[p]))
		for _, method := range apiMethods {
			op := object(item[method])
			if op == nil {
				continue
			}
			o := apiOperation{id: orElseText(str(op["operationId"]), method+"-"+p), method: method, path: p}
			if tags := list(op["tags"]); len(tags) > 0 {
				o.tag = str(tags[0])
			}
			if other, twice := seen[o.id]; twice {
				return c, fmt.Errorf("two operations of the contract have the operationId %s: %s and %s %s", o.id, other, strings.ToUpper(method), p)
			}
			seen[o.id] = strings.ToUpper(method) + " " + p
			o.verb = verbOf(doc, item, op, o)
			c.operations = append(c.operations, o)
		}
	}
	if len(c.operations) == 0 {
		return c, errors.New("the contract has no operation")
	}
	return c, nil
}

// mustHave refuses an operation asked for that the contract does not have.
func (c apiContract) mustHave(asked []string) error {
	for _, id := range asked {
		if !slices.Contains(c.ids(), id) {
			return fmt.Errorf("the contract has no operation %s: it has %s", id, strings.Join(c.ids(), ", "))
		}
	}
	return nil
}

func basePath(server map[string]any) string {
	address := str(server["url"])
	for name, variable := range object(server["variables"]) {
		address = strings.ReplaceAll(address, "{"+name+"}", str(object(variable)["default"]))
	}
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.Trim(u.Path, "/")
}

// resolve follows a reference inside the contract; one to another file is left as it is.
func resolve(doc map[string]any, node any) any {
	for range 10 {
		ref := str(object(node)["$ref"])
		if !strings.HasPrefix(ref, "#/") {
			return node
		}
		node = doc
		for _, part := range strings.Split(ref[2:], "/") {
			node = object(node)[strings.NewReplacer("~1", "/", "~0", "~").Replace(part)]
		}
	}
	return node
}

// verbOf writes an operation as the editor does, and also its body when it is required, without
// which Camel does not refuse a request that has none.
func verbOf(doc, item, op map[string]any, o apiOperation) yamlFields {
	verb := yamlFields{{"id", o.id}, {"path", o.path}, {"to", yamlFields{{"uri", "direct:" + o.id}}}}
	if about := strings.TrimSpace(orElseText(str(op["description"]), str(op["summary"]))); about != "" {
		verb = append(verb, yamlField{"description", about})
	}
	body := object(resolve(doc, op["requestBody"]))
	if types := sortedKeys(object(body["content"])); len(types) > 0 {
		verb = append(verb, yamlField{"consumes", strings.Join(types, ",")})
	}
	responses := object(op["responses"])
	if types := producedTypes(doc, responses); len(types) > 0 {
		verb = append(verb, yamlField{"produces", strings.Join(types, ",")})
	}
	if deprecated, _ := op["deprecated"].(bool); deprecated {
		verb = append(verb, yamlField{"deprecated", true})
	}

	var order []string
	parameters := map[string]yamlFields{}
	for _, given := range append(slices.Clone(list(item["parameters"])), list(op["parameters"])...) {
		p := object(resolve(doc, given))
		name, in := str(p["name"]), str(p["in"])
		// The REST DSL has no parameter in a cookie.
		if name == "" || !slices.Contains([]string{"query", "header", "path"}, in) {
			continue
		}
		key := in + ":" + name
		if _, known := parameters[key]; !known {
			order = append(order, key)
		}
		parameters[key] = parameterOf(doc, p, name, in)
	}
	var params []any
	for _, key := range order {
		params = append(params, parameters[key])
	}
	if required, _ := body["required"].(bool); required {
		params = append(params, yamlFields{{"name", "body"}, {"type", "body"}, {"required", true}})
	}
	if len(params) > 0 {
		verb = append(verb, yamlField{"param", params})
	}

	var messages []any
	for _, code := range sortedKeys(responses) {
		message := yamlFields{{"code", code}}
		if about := strings.TrimSpace(str(object(resolve(doc, responses[code]))["description"])); about != "" {
			message = append(message, yamlField{"message", about})
		}
		messages = append(messages, message)
	}
	if len(messages) > 0 {
		verb = append(verb, yamlField{"responseMessage", messages})
	}

	var security []any
	for _, requirement := range list(op["security"]) {
		for _, key := range sortedKeys(object(requirement)) {
			var scopes []string
			for _, scope := range list(object(requirement)[key]) {
				scopes = append(scopes, str(scope))
			}
			needs := yamlFields{{"key", key}}
			if len(scopes) > 0 {
				needs = append(needs, yamlField{"scopes", strings.Join(scopes, ",")})
			}
			security = append(security, needs)
		}
	}
	if len(security) > 0 {
		verb = append(verb, yamlField{"security", security})
	}
	return verb
}

// producedTypes are the media types of every answer: Camel refuses a caller that accepts none of
// them, and a caller may ask for the one of the errors.
func producedTypes(doc, responses map[string]any) []string {
	var types []string
	for _, code := range sortedKeys(responses) {
		for _, t := range sortedKeys(object(object(resolve(doc, responses[code]))["content"])) {
			if !slices.Contains(types, t) {
				types = append(types, t)
			}
		}
	}
	return types
}

func parameterOf(doc, p map[string]any, name, in string) yamlFields {
	param := yamlFields{{"name", name}, {"type", in}}
	if required, given := p["required"].(bool); given {
		param = append(param, yamlField{"required", required})
	}
	if about := strings.TrimSpace(str(p["description"])); about != "" {
		param = append(param, yamlField{"description", about})
	}
	schema := object(resolve(doc, p["schema"]))
	if kind := str(schema["type"]); kind != "" {
		param = append(param, yamlField{"dataType", kind})
	}
	if value, given := schema["default"]; given && value != nil {
		param = append(param, yamlField{"defaultValue", scalar(value)})
	}
	var allowed []any
	for _, value := range list(schema["enum"]) {
		allowed = append(allowed, yamlFields{{"value", scalar(value)}})
	}
	if len(allowed) > 0 {
		param = append(param, yamlField{"allowableValues", allowed})
	}
	return param
}

func scalar(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	data, _ := json.Marshal(v)
	return string(data)
}

// yamlField and yamlFields are a YAML mapping that keeps its order.
type yamlField struct {
	key   string
	value any
}

type yamlFields []yamlField

// yamlOf writes a mapping or a list at an indent. A text is quoted, in the JSON way.
func yamlOf(v any, indent string) string {
	var b strings.Builder
	write := func(key string, value any) {
		switch value := value.(type) {
		case yamlFields, []any:
			fmt.Fprintf(&b, "%s%s:\n%s", indent, key, yamlOf(value, indent+"  "))
		default:
			data, _ := json.Marshal(value)
			fmt.Fprintf(&b, "%s%s: %s\n", indent, key, data)
		}
	}
	switch v := v.(type) {
	case yamlFields:
		for _, f := range v {
			write(f.key, f.value)
		}
	case []any:
		for _, item := range v {
			b.WriteString(indent + "- " + strings.TrimPrefix(yamlOf(item, indent+"  "), indent+"  "))
		}
	}
	return b.String()
}

// projectRoutes is what the sources of a project already have.
type projectRoutes struct {
	direct map[string]bool
	// served are the routes a REST definition calls; contracts, the contracts one names.
	served, contracts, restIDs map[string]bool
}

var (
	xmlDirect  = regexp.MustCompile(`<from[^>]+uri\s*=\s*["']direct:(?://)?([^"'?]+)`)
	javaDirect = regexp.MustCompile(`from\s*\(\s*"direct:(?://)?([^"?]+)`)
)

func readRoutes(root string) (projectRoutes, error) {
	found := projectRoutes{direct: map[string]bool{}, served: map[string]bool{}, contracts: map[string]bool{}, restIDs: map[string]bool{}}
	err := filepath.WalkDir(filepath.Join(root, "src", "main"), func(p string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || e.IsDir() {
			return err
		}
		extension := filepath.Ext(p)
		if !slices.Contains([]string{".yaml", ".yml", ".xml", ".java"}, extension) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		switch extension {
		case ".xml", ".java":
			pattern := map[string]*regexp.Regexp{".xml": xmlDirect, ".java": javaDirect}[extension]
			for _, m := range pattern.FindAllStringSubmatch(string(data), -1) {
				found.direct[m[1]] = true
			}
		default:
			var tree any
			if yaml.Unmarshal(data, &tree) == nil {
				found.walk(tree)
			}
		}
		return nil
	})
	return found, err
}

func (r *projectRoutes) walk(node any) {
	for _, item := range list(node) {
		r.walk(item)
	}
	for key, value := range object(node) {
		switch key {
		case "from":
			if name := directName(value); name != "" {
				r.direct[name] = true
			}
		case "rest":
			r.readRest(object(value))
		}
		r.walk(value)
	}
}

func (r *projectRoutes) readRest(rest map[string]any) {
	r.restIDs[str(rest["id"])] = true
	if contract := str(object(rest["openApi"])["specification"]); contract != "" {
		r.contracts[strings.TrimPrefix(contract, "classpath:")] = true
	}
	for _, method := range apiMethods {
		for _, verb := range list(rest[method]) {
			if name := directName(object(verb)["to"]); name != "" {
				r.served[name] = true
			}
		}
	}
}

// directName is the name of a direct endpoint, given as a URI or by its parts.
func directName(endpoint any) string {
	uri := str(endpoint)
	given := object(endpoint)
	if given != nil {
		uri = str(given["uri"])
	}
	component, name, _ := strings.Cut(uri, ":")
	if component != "direct" {
		return ""
	}
	name, _, _ = strings.Cut(strings.TrimPrefix(name, "//"), "?")
	return orElseText(name, str(object(given["parameters"])["name"]))
}

func routeText(o apiOperation) string {
	answer := yamlFields{{"constant", yamlFields{{"expression", "Operation " + o.id + " not yet implemented"}}}}
	return yamlOf([]any{yamlFields{{"route", yamlFields{
		{"id", "route-" + o.id},
		{"from", yamlFields{
			{"id", "direct-from-" + o.id}, {"uri", "direct"}, {"parameters", yamlFields{{"name", o.id}}},
			{"steps", []any{yamlFields{{"setBody", yamlFields{{"expression", answer}}}}}},
		}},
	}}}}, "")
}

func restText(id, base string, validate bool, operations []apiOperation) string {
	rest := yamlFields{{"id", id}}
	if base != "" {
		rest = append(rest, yamlField{"path", "/" + base})
	}
	if validate {
		rest = append(rest, yamlField{"clientRequestValidation", true})
	}
	for _, method := range apiMethods {
		var verbs []any
		for _, o := range operations {
			if o.method == method {
				verbs = append(verbs, o.verb)
			}
		}
		if len(verbs) > 0 {
			rest = append(rest, yamlField{method, verbs})
		}
	}
	return yamlOf([]any{yamlFields{{"rest", rest}}}, "")
}

func yamlItems(text []byte) (int, bool) {
	var items []any
	if err := yaml.Unmarshal(text, &items); err != nil {
		return 0, false
	}
	return len(items), true
}

// generated is what the routes of a contract bring to a project.
type generated struct {
	added, kept, left []string
	warning           string
}

func (g generated) print(w io.Writer) {
	for _, line := range []struct {
		what  string
		names []string
	}{
		{"Routes added", g.added},
		{"Routes the project already had, unchanged", g.kept},
		{"Operations of the contract not served", g.left},
	} {
		if len(line.names) > 0 {
			fmt.Fprintf(w, "%s: %s\n", line.what, strings.Join(line.names, ", "))
		}
	}
	if g.warning != "" {
		fmt.Fprintln(w, g.warning)
	}
}

// addRoutes adds to the changes the routes and the REST verbs the operations miss. What the
// project has is not changed: a file only gets routes at its end.
func addRoutes(root, schema, contractFile string, contract []byte, only []string, validate bool, changes edit) (generated, error) {
	var g generated
	c, err := readContract(contract)
	if err != nil {
		return g, err
	}
	has, err := readRoutes(root)
	if err != nil {
		return g, err
	}
	served := has.contracts[strings.TrimPrefix(contractFile, resourcesFolder)]

	byTag := map[string]string{}
	var verbs []apiOperation
	for _, o := range c.operations {
		asked := len(only) == 0 || slices.Contains(only, o.id)
		if !asked {
			if !served && !has.served[o.id] {
				g.left = append(g.left, o.id)
			}
			continue
		}
		if !served && !has.served[o.id] {
			verbs = append(verbs, o)
		}
		if has.direct[o.id] {
			g.kept = append(g.kept, o.id)
			continue
		}
		g.added = append(g.added, o.id)
		byTag[safeFileName(o.tag, "untagged")] += routeText(o)
	}
	for tag, text := range byTag {
		if err := addToRoutes(root, schema, tag, text, changes); err != nil {
			return g, err
		}
	}
	if len(verbs) > 0 {
		id := "rest-api"
		for n := 2; has.restIDs[id]; n++ {
			id = "rest-api-" + strconv.Itoa(n)
		}
		if err := addToRoutes(root, schema, restTag, restText(id, c.base, validate, verbs), changes); err != nil {
			return g, err
		}
	}
	g.warning, err = loadRoutes(root, changes)
	return g, err
}

func addToRoutes(root, schema, tag, text string, changes edit) error {
	names := []string{tag + ".camel.yaml", tag + "-" + safeFileName(schema, "schema") + ".camel.yaml"}
	for _, name := range names {
		file := routesFolder + name
		if _, taken := changes[file]; taken {
			continue
		}
		before, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if errors.Is(err, fs.ErrNotExist) {
			return changes.put(file, []byte(text))
		}
		if err != nil {
			return err
		}
		after := string(before)
		if after != "" && !strings.HasSuffix(after, "\n") {
			after += "\n"
		}
		after += text
		had, readable := yamlItems(before)
		adds, _ := yamlItems([]byte(text))
		// A file whose list is written in another way cannot be continued by adding text to it.
		if has, ok := yamlItems([]byte(after)); readable && ok && has == had+adds {
			return changes.put(file, []byte(after))
		}
	}
	return fmt.Errorf("the routes cannot be added to %s: it is not a list of routes in YAML", routesFolder+names[len(names)-1])
}

// loadRoutes makes sure the integration loads the files of routes/, as the blank template does.
func loadRoutes(root string, changes edit) (warning string, err error) {
	const loads = routesPattern + " = classpath:routes/*.camel.yaml"
	before, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(propertiesFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", changes.put(propertiesFile, []byte(loads+"\n"))
	}
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(before), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if strings.TrimSpace(key) == routesPattern {
			if strings.Contains(value, "routes/") {
				return "", nil
			}
			return fmt.Sprintf("%s in %s does not name routes/: add classpath:routes/*.camel.yaml to it, or these routes are not loaded", routesPattern, propertiesFile), nil
		}
	}
	text := string(before)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	// The folders Camel reads when nothing is said stay read.
	text += loads + ",classpath:camel/*,classpath:camel-template/*,classpath:camel-rest/*\n"
	return "", changes.put(propertiesFile, []byte(text))
}

// fromSchemaFlags are the options of the commands that make routes from a contract.
type fromSchemaFlags struct {
	version    string
	operations []string
	validation bool
}

func (f *fromSchemaFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.version, "version", "", "published version of the contract (default: the last published)")
	cmd.Flags().StringArrayVar(&f.operations, "operations", nil, "operationId of an operation to make a route for; repeat it for several (default: all)")
	cmd.Flags().BoolVar(&f.validation, "validation", true, "refuse the requests that do not follow the contract, before they reach a route")
}

// contractToServe reads the contract and refuses, before anything is written, what cannot be served.
func (f *fromSchemaFlags) contractToServe(ctx context.Context, t target, schema string) (publishedSchema, error) {
	p, err := readPublished(ctx, t, schema, f.version)
	if err != nil {
		return p, err
	}
	if p.artifact.Type != "OPENAPI" {
		return p, fmt.Errorf("the schema %s is of type %s: routes are made from an OPENAPI contract only. Copy it in the project with rmia project schema link, then write the routes that use it", schema, p.artifact.Type)
	}
	content, err := frozen(p.artifact.Type, p.content)
	if err != nil {
		return p, err
	}
	c, err := readContract(content)
	if err != nil {
		return p, err
	}
	return p, c.mustHave(f.operations)
}

func (f *fromSchemaFlags) write(cmd *cobra.Command, t target, repo repository, name, at string, p publishedSchema, in commitFlags) error {
	ctx := cmd.Context()
	root, done, err := checkout(ctx, t, repo, name, at)
	defer done()
	if err != nil {
		return err
	}
	links, err := readLinks(root)
	if err != nil {
		return err
	}
	schema := p.artifact.ID
	if known := links.of(schema); known != nil && known.Version != p.version.Version {
		return fmt.Errorf("%s has %s %s: replace it by %s with rmia project schema update %s %s, or give --version %s", name, schema, known.Version, p.version.Version, name, schema, known.Version)
	}
	changes := edit{}
	file, err := copySchema(root, t.businessUnit, p, changes)
	if err != nil {
		return err
	}
	g, err := addRoutes(root, schema, file, changes[file], f.operations, f.validation, changes)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	err = addPomFrom(root, t.businessUnit, name, changes)
	if errors.Is(err, pom.ErrOwnPom) {
		fmt.Fprintf(w, "The project keeps its %s by hand: add to it camel-quarkus-rest, camel-quarkus-direct and camel-quarkus-yaml-dsl when they are missing\n", pom.File)
	} else if err != nil {
		return err
	}
	g.print(w)
	message := orElseText(in.message, fmt.Sprintf("Serve the contract %s %s", schema, p.version.Version))
	return commitEdit(ctx, t, repo, name, at, message, changes, cmd)
}

func newRouteFromSchemaCommand(d Deps) *cobra.Command {
	var s scope
	var from fromSchemaFlags
	var in commitFlags
	cmd := &cobra.Command{
		Use:   "from-schema <project> <schema>",
		Short: "Add to a project the routes that serve an OpenAPI contract",
		Long: `Copies a published OpenAPI contract into the project, as rmia project schema link does, and adds what
serves it, in one commit: a REST definition with the operations, one route for each, which starts
from direct:<operationId> and answers that it is not written yet, and the dependencies of pom.xml.
The files go under src/main/resources/routes, one per tag, as the integration editor writes them.
The paths start with the path of the first server of the contract.

The routes the project has are not changed: an operation with a route already keeps it.

With --validation, on unless it is false, a request is refused before it reaches a route when it
lacks a required query parameter, header or body, or has a value the contract does not list, an
unreadable JSON or a content type the contract does not name. The fields of the body are not
compared with their schema.

Needs:    rmia login; rmia set-bu or --business-unit; the project; a published version of the contract.
Writes:   one commit on the branch of the project.
Prints:   the routes added and those kept, one line per file, then the commit.
Again:    safe: only the operations without a route get one.
Next:     write what each route does with rmia project write, then run it with rmia integration create <name> --project <project>.`,
		Example: `  rmia route from-schema shop orders
  rmia route from-schema shop orders --version 1.2.0 --operations createOrder --operations getOrder`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			repo, at, err := branchOf(cmd.Context(), t, args[0], in.branch)
			if err != nil {
				return err
			}
			p, err := from.contractToServe(cmd.Context(), t, args[1])
			if err != nil {
				return err
			}
			return from.write(cmd, t, repo, args[0], at, p, in)
		},
	}
	from.bind(cmd)
	in.bind(cmd)
	s.bindBusinessUnit(cmd)
	return cmd
}

func newProjectFromSchemaCommand(d Deps) *cobra.Command {
	var s scope
	var from fromSchemaFlags
	var description string
	cmd := &cobra.Command{
		Use:   "from-schema <name> <schema>",
		Short: "Create a project that serves an OpenAPI contract",
		Long: `Creates a private project from the template Blank Routes, then adds to it the contract, the REST
definition and one route per operation, as rmia route from-schema does. The contract is read first:
no project is created when it cannot be served.

Needs:    rmia login; rmia set-bu or --business-unit; a published version of the contract.
Writes:   the project in the Git source, then one commit.
Prints:   the project, the routes added, one line per file, then the commit.
Again:    refused: the name is taken. rmia route from-schema adds the contract to a project that exists.
Next:     write what each route does with rmia project write, then run it with rmia integration create <name> --project <project>.`,
		Example: `  rmia project from-schema shop orders
  rmia project from-schema shop orders --version 1.2.0 --description "Orders of the web shop"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := checkProjectName(args[0])
			if err != nil {
				return err
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			p, err := from.contractToServe(ctx, t, args[1])
			if err != nil {
				return err
			}
			if err := ensureGitSource(ctx, t, cmd.ErrOrStderr()); err != nil {
				return err
			}
			created, err := generateProject(ctx, t, name, blankTemplate, description)
			if err != nil {
				return err
			}
			name = orElseText(created.Name, name)
			fmt.Fprintf(cmd.OutOrStdout(), "Project %s created from %s\n", name, blankTemplate)
			if err := awaitFiles(ctx, t, name); err != nil {
				return fmt.Errorf("the project %s is created, without the contract: %w. Add it with rmia route from-schema %s %s", name, err, name, args[1])
			}
			repo, at, err := branchOf(ctx, t, name, "")
			if err == nil {
				err = from.write(cmd, t, repo, name, at, p, commitFlags{})
			}
			if err != nil {
				return fmt.Errorf("the project %s is created, without the contract: %w. Add it with rmia route from-schema %s %s", name, err, name, args[1])
			}
			return nil
		},
	}
	from.bind(cmd)
	cmd.Flags().StringVar(&description, "description", "", "description of the project")
	s.bindBusinessUnit(cmd)
	return cmd
}

// awaitFiles waits for a project just made from a template to have its files, which the Git
// source may copy after answering.
func awaitFiles(ctx context.Context, t target, name string) error {
	deadline := time.Now().Add(time.Minute)
	for {
		_, _, err := t.api.Download(ctx, t.path("/assets/v1/repositories/%s/%s/archive", t.businessUnit, name), t.businessUnit)
		if !isStatus(err, http.StatusConflict) || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(fetchRetry):
		}
	}
}
