package pom

import (
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// The inspection of the sources follows @orsetra/camel-pom-gen, which writes the pom.xml in the Web
// IDE: a project gets the same dependencies from both.

type found struct {
	uris      []string
	formats   []string
	languages []string
	steps     []string
	types     []string
	rest      bool
	openAPI   bool
}

// yamlSteps are the steps that bring a dependency of their own, in both spellings of the YAML DSL.
var yamlSteps = map[string]string{
	"log": "log", "bean": "bean", "circuitBreaker": "circuitBreaker", "circuit-breaker": "circuitBreaker",
}

var notAFormat = map[string]bool{
	"id": true, "description": true, "disabled": true, "variableSend": true, "variableReceive": true,
}

var uriLike = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]*:`)

var (
	javaEndpoints = compile(
		`from\s*\(\s*"([a-zA-Z0-9-]+:[^"]+)"`, `fromF\s*\(\s*"([a-zA-Z0-9-]+:[^"]+)"`,
		`\.to\s*\(\s*"([a-zA-Z0-9-]+:[^"]+)"`, `\.toD\s*\(\s*"([a-zA-Z0-9-]+:[^"]+)"`,
		`\.toF\s*\(\s*"([a-zA-Z0-9-]+:[^"]+)"`, `\.wireTap\s*\(\s*"([a-zA-Z0-9-]+:[^"]+)"`)
	javaSteps = map[string]*regexp.Regexp{
		"log":            regexp.MustCompile(`\.log\s*\(`),
		"bean":           regexp.MustCompile(`\.bean\(.*\)`),
		"circuitBreaker": regexp.MustCompile(`\.circuitBreaker\(\)`),
	}
	javaType    = regexp.MustCompile(`.*(org\.apache\.camel.*(?:Component|DataFormat|Language))`)
	javaFormat  = regexp.MustCompile(`\.(?:marshal|unmarshal)\(\s*\)\s*\.\s*([a-zA-Z0-9]+)\s*\(([^)]*)\)`)
	javaLibrary = regexp.MustCompile(`JsonLibrary\.([A-Za-z]+)`)
	javaBindy   = regexp.MustCompile(`BindyType\.([A-Za-z]+)`)

	xmlEndpoints = compile(
		`<from[^>]+uri\s*=\s*["']([a-zA-Z0-9-]+:[^"']+)["']`,
		`<to\s[^>]*uri\s*=\s*["']([a-zA-Z0-9-]+:[^"']+)["']`,
		`<toD[^>]+uri\s*=\s*["']([a-zA-Z0-9-]+:[^"']+)["']`,
		`<wireTap[^>]+uri\s*=\s*["']([a-zA-Z0-9-]+:[^"']+)["']`,
		`<from>\s*<!\[CDATA\[([a-zA-Z0-9-]+:[^\]]+)\]\]>\s*</from>`,
		`<to>\s*<!\[CDATA\[([a-zA-Z0-9-]+:[^\]]+)\]\]>\s*</to>`,
		`\bdeadLetterUri\s*=\s*["']([a-zA-Z0-9-]+:[^"']+)["']`,
		`<(?:pollEnrich|enrich)\b[^>]*>\s*<(?:constant|simple)\b[^>]*>\s*([a-zA-Z][a-zA-Z0-9-]*:[^<]+?)\s*<`)
	xmlSteps = map[string]*regexp.Regexp{
		"log":            regexp.MustCompile(`<log[\s/>]`),
		"bean":           regexp.MustCompile(`<bean[\s/>]`),
		"circuitBreaker": regexp.MustCompile(`<circuitBreaker[\s/>]`),
	}
	xmlKamelet   = regexp.MustCompile(`<kamelet\b[^>]*\bname\s*=\s*["']([a-z0-9-.]+)["']`)
	xmlLanguage  = regexp.MustCompile(`<language\b[^>]*\blanguage\s*=\s*["']([a-zA-Z0-9-]+)["']`)
	xmlRest      = regexp.MustCompile(`<(?:rest|restConfiguration)[\s>/]`)
	xmlOpenAPI   = regexp.MustCompile(`<openApi[\s>/]`)
	xmlFormat    = regexp.MustCompile(`<(?:marshal|unmarshal)\b[^>]*>\s*<([a-zA-Z0-9]+)([^>]*)>`)
	xmlAttribute = regexp.MustCompile(`([a-zA-Z0-9:-]+)\s*=\s*["']([^"']*)["']`)

	// Read in the text of every DSL.
	textJSON         = regexp.MustCompile(`JsonLibrary\.Jackson|\.json\(\)`)
	textRest         = regexp.MustCompile(`restConfiguration\(\)|rest\s*\([^)]*\)|rest\s*\{`)
	textOpenAPI      = regexp.MustCompile(`\.openApi\s*\([^)]*\)`)
	textLanguage     = regexp.MustCompile(`language\s*\(\s*["']([a-zA-Z0-9-]+[^"']+)["']\s*,.*\)`)
	textErrorHandler = regexp.MustCompile(`errorHandler\s*\(\s*deadLetterChannel\s*\(\s*["']([a-zA-Z0-9-]+:[^"']+)["']\s*\)`)
)

func compile(patterns ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		out[i] = regexp.MustCompile(p)
	}
	return out
}

func matches(re *regexp.Regexp, text string) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

// languageOf names the DSL of a source by its extension, as the loaders of the catalog do.
func languageOf(name string) string {
	switch {
	case strings.HasSuffix(name, ".java"):
		return "java"
	case strings.HasSuffix(name, ".yaml"), strings.HasSuffix(name, ".yml"):
		return "yaml"
	case strings.HasSuffix(name, ".xml"):
		return "xml"
	case strings.HasSuffix(name, ".groovy"):
		return "groovy"
	case strings.HasSuffix(name, ".js"):
		return "js"
	case strings.HasSuffix(name, ".kts"):
		return "kts"
	}
	return ""
}

// inspect gives the dependencies of a source, as groupId:artifactId, and the components it uses that
// the catalog does not have: those bring no dependency.
func (c *catalog) inspect(name, text string) (deps, unknown []string) {
	language := languageOf(name)
	var f found
	switch language {
	case "java":
		f = c.inspectJava(text)
	case "yaml":
		var tree any
		// A file that does not parse brings nothing but its loader: the build says what is wrong.
		if yaml.Unmarshal([]byte(text), &tree) == nil {
			f.walk(tree, c.languages, false)
		}
	case "xml":
		f = c.inspectXML(text)
	default:
		return nil, nil
	}

	deps, unknown = c.resolve(f, text)
	// Without the DSL that reads it, a route is never loaded, and nothing says so.
	return append(deps, c.loaders[language]), unknown
}

func (c *catalog) resolve(f found, text string) (deps, unknown []string) {
	add := func(a *artifact) {
		if a == nil || a.isCore() {
			return
		}
		deps = append(deps, a.id())
		for _, d := range a.Dependencies {
			deps = append(deps, d.id())
		}
	}
	f.uris = append(f.uris, matches(textErrorHandler, text)...)
	for _, uri := range f.uris {
		scheme := schemeOf(uri)
		if strings.Contains(scheme, "{{") || strings.Contains(scheme, "${") {
			continue
		}
		a := c.component(scheme)
		if a == nil && !slices.Contains(unknown, scheme) {
			unknown = append(unknown, scheme)
		}
		add(a)
		if parts := strings.Split(uri, ":"); scheme == "dataformat" && len(parts) >= 3 {
			add(c.formats[parts[1]])
		}
	}
	if textJSON.MatchString(text) {
		add(c.formats["jackson"])
	}
	openAPI := f.openAPI || textOpenAPI.MatchString(text)
	if f.rest || f.openAPI || textRest.MatchString(text) {
		deps = append(deps, c.capabilities["rest"]...)
	}
	if openAPI {
		add(c.schemes["rest-openapi"])
	}
	for _, step := range f.steps {
		if step == "circuitBreaker" {
			deps = append(deps, c.capabilities["circuit-breaker"]...)
		} else {
			add(c.schemes[step])
		}
	}
	for _, language := range append(f.languages, matches(textLanguage, text)...) {
		add(c.language(strings.TrimSpace(language)))
	}
	for _, format := range f.formats {
		add(c.formats[format])
	}
	for _, t := range f.types {
		add(c.types[t])
	}
	return deps, unknown
}

func schemeOf(uri string) string {
	if i := strings.Index(uri, ":"); i > 0 {
		return uri[:i]
	}
	return uri
}

// formatID is the name the catalog gives a data format. A few are a family whose option says which
// member: json by its library, bindy by its type, avro and protobuf when Jackson reads them.
func formatID(name, library, kind string) string {
	switch name {
	case "json":
		if library == "" {
			return "jackson"
		}
		return strings.ToLower(library)
	case "bindy":
		if kind == "" {
			return "bindyCsv"
		}
		return "bindy" + strings.ToUpper(kind[:1]) + strings.ToLower(kind[1:])
	case "avro", "protobuf":
		if strings.EqualFold(library, "jackson") {
			return name + "Jackson"
		}
	case "yaml":
		return "snakeYaml"
	}
	return name
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

// uriOf reads an endpoint given as a string, or in the uri of a block.
func uriOf(v any) string {
	if block, ok := v.(map[string]any); ok {
		return text(block["uri"])
	}
	return text(v)
}

func (f *found) addURI(uri string) {
	if uri != "" {
		f.uris = append(f.uris, uri)
	}
}

// walk reads the whole tree: steps are held by when, otherwise, doTry, split and others, not only
// by steps.
func (f *found) walk(node any, languages map[string]bool, inParameters bool) {
	if list, ok := node.([]any); ok {
		for _, item := range list {
			f.walk(item, languages, inParameters)
		}
		return
	}
	block, ok := node.(map[string]any)
	if !ok {
		return
	}

	// The keys of the parameters of an endpoint are its options: a log there is not a step.
	if !inParameters {
		for key := range block {
			if step, ok := yamlSteps[key]; ok {
				f.steps = append(f.steps, step)
			}
			if languages[key] {
				f.languages = append(f.languages, key)
			}
		}
		if l, ok := block["language"].(map[string]any); ok && text(l["language"]) != "" {
			f.languages = append(f.languages, text(l["language"]))
		}
	}

	f.addURI(text(block["deadLetterUri"]))
	for _, key := range []string{"from", "to", "to-d", "toD", "wire-tap", "wireTap"} {
		f.addURI(uriOf(block[key]))
	}
	for _, key := range []string{"poll-enrich", "pollEnrich", "enrich"} {
		if step, ok := block[key].(map[string]any); ok {
			f.urisUnder(step["expression"])
		}
	}
	for _, key := range []string{"marshal", "unmarshal"} {
		switch step := block[key].(type) {
		case string:
			f.formats = append(f.formats, step)
		case map[string]any:
			for name, value := range step {
				if notAFormat[name] {
					continue
				}
				options, _ := value.(map[string]any)
				f.formats = append(f.formats, formatID(name, text(options["library"]), text(options["type"])))
			}
		}
	}
	for _, key := range []string{"rest", "restConfiguration", "rest-configuration"} {
		switch step := block[key].(type) {
		case []any:
			f.rest = true
		case map[string]any:
			f.rest = true
			if key == "rest" && (step["openApi"] != nil || step["open-api"] != nil) {
				f.openAPI = true
			}
		}
	}
	name := text(block["kamelet"])
	if step, ok := block["kamelet"].(map[string]any); ok {
		name = text(step["name"])
	}
	if name != "" && !strings.Contains(name, "/") {
		f.addURI("kamelet:" + name)
	}

	for key, value := range block {
		f.walk(value, languages, inParameters || key == "parameters")
	}
}

func (f *found) urisUnder(node any) {
	switch v := node.(type) {
	case string:
		if uriLike.MatchString(v) {
			f.addURI(v)
		}
	case []any:
		for _, item := range v {
			f.urisUnder(item)
		}
	case map[string]any:
		for _, value := range v {
			f.urisUnder(value)
		}
	}
}

func (c *catalog) inspectJava(source string) found {
	var f found
	for _, re := range javaEndpoints {
		f.uris = append(f.uris, matches(re, source)...)
	}
	f.addSteps(javaSteps, source)
	for name := range c.languages {
		if regexp.MustCompile(`(?:^|[^a-zA-Z0-9_])` + regexp.QuoteMeta(name) + `\s*\(`).MatchString(source) {
			f.languages = append(f.languages, name)
		}
	}
	if strings.Contains(source, "jsonpathWriteAsString") {
		f.languages = append(f.languages, "jsonpath")
	}
	for _, m := range javaFormat.FindAllStringSubmatch(source, -1) {
		first := func(re *regexp.Regexp) string {
			if got := re.FindStringSubmatch(m[2]); got != nil {
				return got[1]
			}
			return ""
		}
		f.formats = append(f.formats, formatID(m[1], first(javaLibrary), first(javaBindy)))
	}
	f.types = matches(javaType, source)
	return f
}

func (c *catalog) inspectXML(source string) found {
	var f found
	for _, re := range xmlEndpoints {
		f.uris = append(f.uris, matches(re, source)...)
	}
	for _, name := range matches(xmlKamelet, source) {
		f.addURI("kamelet:" + name)
	}
	f.addSteps(xmlSteps, source)
	f.languages = matches(xmlLanguage, source)
	for name := range c.languages {
		if regexp.MustCompile(`<` + regexp.QuoteMeta(name) + `[\s/>]`).MatchString(source) {
			f.languages = append(f.languages, name)
		}
	}
	for _, m := range xmlFormat.FindAllStringSubmatch(source, -1) {
		attributes := map[string]string{}
		for _, a := range xmlAttribute.FindAllStringSubmatch(m[2], -1) {
			attributes[a[1]] = a[2]
		}
		f.formats = append(f.formats, formatID(m[1], attributes["library"], attributes["type"]))
	}
	f.openAPI = xmlOpenAPI.MatchString(source)
	f.rest = f.openAPI || xmlRest.MatchString(source)
	return f
}

func (f *found) addSteps(steps map[string]*regexp.Regexp, source string) {
	for step, re := range steps {
		if re.MatchString(source) {
			f.steps = append(f.steps, step)
		}
	}
}
