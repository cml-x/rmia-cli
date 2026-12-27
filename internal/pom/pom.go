// Package pom writes the dependencies of a Camel project in its pom.xml, from its routes and from
// what it declares in .camel.json.
package pom

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// File is the pom.xml, at the top of the project.
const File = "pom.xml"

// Manifest is what a project declares of itself, at its top: its dependencies beside those of its
// routes, among them the ones that send the metrics and the traces.
const Manifest = ".camel.json"

const quarkusGroup = "org.apache.camel.quarkus"

// ErrOwnPom is the answer for a project that keeps its pom.xml by hand.
var ErrOwnPom = errors.New(Manifest + ` says "generatePom": false: the project keeps its pom.xml by hand`)

//go:embed template.xml
var template string

//go:embed camel.json
var manifestTemplate string

// Result is a pom.xml regenerated. Added and Unused are groupId:artifactId. Unused are the
// components of Camel that neither a route nor .camel.json names, removed only when pruning: code,
// an option or a stylesheet may still need them. Ignored are the declarations of .camel.json that
// are left to write by hand, Unknown the components, with their file, whose dependency is not known.
// Manifest is the .camel.json to add to a project that has none.
type Result struct {
	Content, Manifest []byte
	Changed           bool
	Added, Unused     []string
	Ignored, Unknown  []string
}

type dependency struct {
	coordinates
	version string
	// from is the file that needs it: a source, before .camel.json.
	from string
}

// Regenerate computes the pom.xml of the project in root, without writing it. In a pom.xml that
// exists, only dependencies change: those missing are added and, with prune, the unused ones are
// removed, unless they carry more than their name.
func Regenerate(root, groupID, artifactID string, prune bool) (Result, error) {
	c, err := loadCatalog()
	if err != nil {
		return Result{}, err
	}
	data, err := os.ReadFile(filepath.Join(root, Manifest))
	var added []byte
	if errors.Is(err, os.ErrNotExist) {
		name, _ := json.Marshal(artifactID)
		added = []byte(strings.Replace(strings.ReplaceAll(manifestTemplate, "\r\n", "\n"), `"{{name}}"`, string(name), 1))
		data = added
	} else if err != nil {
		return Result{}, err
	}
	wanted, left, err := c.wanted(root, data)
	if err != nil {
		return Result{}, err
	}
	res := Result{Ignored: left.ignored, Unknown: left.unknown, Manifest: added}

	before, err := os.ReadFile(filepath.Join(root, File))
	if errors.Is(err, os.ErrNotExist) {
		text := strings.ReplaceAll(template, "\r\n", "\n")
		for token, value := range map[string]string{
			"{{groupId}}": groupID, "{{artifactId}}": artifactID,
			"{{outputTimestamp}}": time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		} {
			text = strings.ReplaceAll(text, token, escape(value))
		}
		res.Content, res.Added, res.Unused, err = edit([]byte(text), wanted, prune)
		res.Changed = true
		return res, err
	}
	if err != nil {
		return res, err
	}
	res.Content, res.Added, res.Unused, err = edit(before, wanted, prune)
	res.Changed = !bytes.Equal(before, res.Content)
	return res, err
}

// leftOut is what no dependency was found for.
type leftOut struct{ ignored, unknown []string }

// wanted lists what the sources use and what .camel.json declares.
func (c *catalog) wanted(root string, manifest []byte) ([]dependency, leftOut, error) {
	var left leftOut
	byID := map[string]dependency{}
	add := func(id, version, from string) {
		group, name, _ := strings.Cut(id, ":")
		d, known := byID[id]
		if !known || version != "" {
			d = dependency{coordinates{group, name}, version, from}
		} else if d.from == Manifest {
			d.from = from
		}
		byID[id] = d
	}

	declared, err := readManifest(manifest)
	if err != nil {
		return nil, left, err
	}
	for _, d := range declared {
		id, version, ok := coordinatesOf(d)
		if !ok {
			left.ignored = append(left.ignored, d)
			continue
		}
		add(id, version, Manifest)
		if a := c.artifacts[strings.TrimPrefix(id, quarkusGroup+":")]; a != nil {
			for _, t := range a.Dependencies {
				add(t.id(), "", Manifest)
			}
		}
	}

	for _, dir := range []string{"src/main/resources", "src/main/java"} {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(dir)), func(p string, e fs.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil || e.IsDir() {
				return err
			}
			if language := languageOf(p); language == "" || (language == "java") != (dir == "src/main/java") {
				return nil
			}
			source, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			deps, unknown := c.inspect(p, string(source))
			for _, id := range deps {
				add(id, "", filepath.ToSlash(rel))
			}
			for _, scheme := range unknown {
				left.unknown = append(left.unknown, scheme+" ("+filepath.ToSlash(rel)+")")
			}
			return nil
		})
		if err != nil {
			return nil, left, err
		}
	}

	out := make([]dependency, 0, len(byID))
	for _, d := range byID {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id() < out[j].id() })
	return out, left, nil
}

func readManifest(data []byte) ([]string, error) {
	var m struct {
		GeneratePom  any   `json:"generatePom"`
		Dependencies []any `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", Manifest, err)
	}
	if m.GeneratePom == false {
		return nil, ErrOwnPom
	}
	var out []string
	for _, d := range m.Dependencies {
		if s := strings.TrimSpace(text(d)); s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

// coordinatesOf reads a declaration: camel:<name>, camel-quarkus:<name>, camel-k:<name> or
// mvn:<groupId>:<artifactId>[:<version>]. A bom: or a github: also needs another section.
func coordinatesOf(declared string) (id, version string, ok bool) {
	kind, rest, _ := strings.Cut(declared, ":")
	if rest == "" {
		return "", "", false
	}
	switch kind {
	case "camel", "camel-quarkus":
		if !strings.HasPrefix(rest, "camel-") {
			rest = "camel-quarkus-" + rest
		}
		return quarkusGroup + ":" + rest, "", true
	case "camel-k":
		if !strings.HasPrefix(rest, "camel-k-") {
			rest = "camel-k-" + rest
		}
		return "org.apache.camel.k:" + rest, "", true
	case "mvn":
		parts := strings.Split(rest, ":")
		if len(parts) < 2 || len(parts) > 3 {
			return "", "", false
		}
		if len(parts) == 3 && !strings.HasPrefix(parts[0], "org.apache.camel") {
			version = parts[2]
		}
		return parts[0] + ":" + parts[1], version, true
	}
	return "", "", false
}

// present is a dependency of the pom.xml, from start to end in its text. It is plain when it holds
// only its groupId and its artifactId.
type present struct {
	coordinates
	start, end int
	plain      bool
}

// layout is what edit needs of a pom.xml: its own dependencies, not those of dependencyManagement,
// of a plugin or of a profile, and where a new one goes.
type layout struct {
	dependencies []present
	// close is the start of </dependencies>, or -1 without that section.
	close int
	// empty is a section written <dependencies/>, whose text starts at close.
	empty int
	// section is where a missing section goes.
	section int
}

func read(content []byte) (layout, error) {
	l := layout{close: -1, section: -1}
	dec := xml.NewDecoder(bytes.NewReader(content))
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var path []string
	var current present
	var value strings.Builder
	for {
		start := int(dec.InputOffset())
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return l, fmt.Errorf("%s cannot be read: %w", File, err)
		}
		end := int(dec.InputOffset())
		switch t := token.(type) {
		case xml.StartElement:
			path = append(path, t.Name.Local)
			value.Reset()
			switch strings.Join(path, "/") {
			case "project/dependencies/dependency":
				current = present{start: start, plain: true}
			case "project/dependencies":
				if bytes.HasSuffix(content[start:end], []byte("/>")) {
					l.empty = end - start
				}
			case "project/build":
				l.section = start
			}
		case xml.CharData:
			value.Write(t)
		case xml.Comment:
			if len(path) == 3 && path[1] == "dependencies" {
				current.plain = false
			}
		case xml.EndElement:
			switch where := strings.Join(path, "/"); where {
			case "project/dependencies/dependency/groupId":
				current.GroupID = strings.TrimSpace(value.String())
			case "project/dependencies/dependency/artifactId":
				current.ArtifactID = strings.TrimSpace(value.String())
			case "project/dependencies/dependency":
				current.end = end
				l.dependencies = append(l.dependencies, current)
			case "project/dependencies":
				l.close = start - l.empty
			case "project":
				if l.section < 0 {
					l.section = start
				}
			default:
				if strings.HasPrefix(where, "project/dependencies/dependency/") {
					current.plain = false
				}
			}
			path = path[:len(path)-1]
		}
	}
	if l.section < 0 {
		return l, fmt.Errorf("%s has no <project>", File)
	}
	return l, nil
}

func edit(content []byte, wanted []dependency, prune bool) (out []byte, added, unused []string, err error) {
	l, err := read(content)
	if err != nil {
		return nil, nil, nil, err
	}
	newline := "\n"
	if bytes.Contains(content, []byte("\r\n")) {
		newline = "\r\n"
	}

	needed := map[string]bool{}
	for _, d := range wanted {
		needed[d.id()] = true
	}
	here := map[string]bool{}
	for _, d := range l.dependencies {
		here[d.id()] = true
	}
	var missing []dependency
	for _, d := range wanted {
		if !here[d.id()] {
			missing = append(missing, d)
			added = append(added, d.id())
		}
	}

	var b bytes.Buffer
	from := 0
	for _, d := range l.dependencies {
		if needed[d.id()] || !d.plain || d.GroupID != quarkusGroup {
			continue
		}
		unused = append(unused, d.id())
		if !prune {
			continue
		}
		start, end := wholeLines(content, d.start, d.end)
		b.Write(content[from:start])
		from = end
	}
	if len(missing) > 0 {
		at, skip := l.close, l.empty
		if at < 0 {
			at, skip = l.section, 0
		}
		indent := indentOf(content, at)
		withSection := l.close < 0 || l.empty > 0
		lineStart, _ := wholeLines(content, at, at)
		b.Write(content[from:lineStart])
		if withSection {
			b.WriteString(indent + "<dependencies>" + newline)
		}
		for _, d := range missing {
			writeDependency(&b, d, indent+"  ", newline)
		}
		if withSection {
			b.WriteString(indent + "</dependencies>" + newline)
		}
		from = lineStart
		if skip > 0 {
			_, from = wholeLines(content, at, at+skip)
		}
	}
	b.Write(content[from:])
	return b.Bytes(), added, unused, nil
}

// wholeLines widens a range to the lines that hold nothing else.
func wholeLines(content []byte, start, end int) (int, int) {
	s := start
	for s > 0 && (content[s-1] == ' ' || content[s-1] == '\t') {
		s--
	}
	if s > 0 && content[s-1] != '\n' {
		return start, end
	}
	e := end
	for e < len(content) && (content[e] == ' ' || content[e] == '\t' || content[e] == '\r') {
		e++
	}
	if e < len(content) && content[e] == '\n' {
		return s, e + 1
	}
	return s, end
}

func indentOf(content []byte, at int) string {
	s := at
	for s > 0 && (content[s-1] == ' ' || content[s-1] == '\t') {
		s--
	}
	return string(content[s:at])
}

func writeDependency(b *bytes.Buffer, d dependency, indent, newline string) {
	line := func(s string) { b.WriteString(indent + s + newline) }
	line("<dependency>")
	line("  <groupId>" + escape(d.GroupID) + "</groupId>")
	line("  <artifactId>" + escape(d.ArtifactID) + "</artifactId>")
	if d.version != "" {
		line("  <version>" + escape(d.version) + "</version>")
	}
	line("</dependency>")
}

func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
