// Package catalog reads the Camel catalog of the integration editor: the components, kamelets
// and processors it offers, for one runtime and one version of Camel.
package catalog

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Index is index.json: one definition per runtime and version.
type Index struct {
	Definitions []Definition `json:"definitions"`
}

type Definition struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Runtime  string `json:"runtime"`
	FileName string `json:"fileName"`
}

// VersionIndex lists the aggregate files of one definition, relative to its own folder.
type VersionIndex struct {
	Name     string                 `json:"name"`
	Version  string                 `json:"version"`
	Runtime  string                 `json:"runtime"`
	Catalogs map[string]CatalogFile `json:"catalogs"`
}

type CatalogFile struct {
	File string `json:"file"`
}

// Runtimes are the runtimes of the editor, by the key the CLI takes.
var Runtimes = []struct{ Key, Name string }{
	{"main", "Main"},
	{"quarkus", "Quarkus"},
	{"springboot", "Spring Boot"},
}

func RuntimeName(key string) (string, error) {
	for _, r := range Runtimes {
		if r.Key == key {
			return r.Name, nil
		}
	}
	return "", fmt.Errorf("--runtime is main, quarkus or springboot, not %q", key)
}

// CompareVersions is the editor's comparison: dotted numbers, a part that is not a number
// counting as equal. It is above zero when a is the newer.
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		x, okx := part(pa, i)
		y, oky := part(pb, i)
		if !okx || !oky || x == y {
			continue
		}
		if x > y {
			return 1
		}
		return -1
	}
	return 0
}

func part(parts []string, i int) (int, bool) {
	if i >= len(parts) {
		return 0, true
	}
	n, err := strconv.Atoi(parts[i])
	return n, err == nil
}

// OfRuntime gives the definitions of a runtime, newest first.
func (x Index) OfRuntime(runtime string) []Definition {
	var defs []Definition
	for _, d := range x.Definitions {
		if d.Runtime == runtime {
			defs = append(defs, d)
		}
	}
	sort.SliceStable(defs, func(i, j int) bool { return CompareVersions(defs[i].Version, defs[j].Version) > 0 })
	return defs
}

// Pick is the definition of a runtime and a version; without a version, the newest.
func (x Index) Pick(runtime, version string) (Definition, error) {
	defs := x.OfRuntime(runtime)
	if len(defs) == 0 {
		return Definition{}, fmt.Errorf("the catalog has no version for the runtime %s", runtime)
	}
	if version == "" {
		return defs[0], nil
	}
	versions := make([]string, len(defs))
	for i, d := range defs {
		if d.Version == version {
			return d, nil
		}
		versions[i] = d.Version
	}
	return Definition{}, fmt.Errorf("no version %s for the runtime %s; there are: %s", version, runtime, strings.Join(versions, ", "))
}

const (
	Component = "component"
	Kamelet   = "kamelet"
	Processor = "processor"
)

// Tile is an entry as the editor's catalog shows it.
type Tile struct {
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags"`
	Version     string   `json:"version,omitempty"`
	Support     string   `json:"support,omitempty"`
	Provider    string   `json:"provider,omitempty"`
}

type ComponentModel struct {
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Deprecated   bool   `json:"deprecated"`
	Label        string `json:"label"`
	SupportLevel string `json:"supportLevel"`
	GroupID      string `json:"groupId"`
	ArtifactID   string `json:"artifactId"`
	Version      string `json:"version"`
	Scheme       string `json:"scheme"`
	Syntax       string `json:"syntax"`
	Provider     string `json:"provider"`
	ConsumerOnly bool   `json:"consumerOnly"`
	ProducerOnly bool   `json:"producerOnly"`
}

type Property struct {
	Index        int      `json:"index"`
	Kind         string   `json:"kind"`
	DisplayName  string   `json:"displayName"`
	Group        string   `json:"group"`
	Required     bool     `json:"required"`
	Type         string   `json:"type"`
	Enum         []string `json:"enum"`
	DefaultValue any      `json:"defaultValue"`
	Deprecated   bool     `json:"deprecated"`
	Secret       bool     `json:"secret"`
	Description  string   `json:"description"`
}

type ComponentEntry struct {
	Component  ComponentModel      `json:"component"`
	Properties map[string]Property `json:"properties"`
}

type PatternModel struct {
	Name         string `json:"name"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Label        string `json:"label"`
	Deprecated   bool   `json:"deprecated"`
	SupportLevel string `json:"supportLevel"`
	Provider     string `json:"provider"`
}

type PatternEntry struct {
	Model      PatternModel        `json:"model"`
	Properties map[string]Property `json:"properties"`
}

type KameletProperty struct {
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Type        string          `json:"type"`
	Default     json.RawMessage `json:"default"`
	Example     json.RawMessage `json:"example"`
	Format      string          `json:"format"`
}

type KameletEntry struct {
	Metadata struct {
		Name        string            `json:"name"`
		Annotations map[string]string `json:"annotations"`
		Labels      map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Definition struct {
			Title       string                     `json:"title"`
			Description string                     `json:"description"`
			Required    []string                   `json:"required"`
			Properties  map[string]KameletProperty `json:"properties"`
		} `json:"definition"`
	} `json:"spec"`
}

const (
	annotationVersion  = "camel.apache.org/catalog.version"
	annotationProvider = "camel.apache.org/provider"
	annotationSupport  = "camel.apache.org/kamelet.support.level"
	labelKameletType   = "camel.apache.org/kamelet.type"
)

func (k KameletEntry) Type() string { return k.Metadata.Labels[labelKameletType] }

func splitLabel(label string) []string {
	if label == "" {
		return nil
	}
	return strings.Split(label, ",")
}

func ComponentTile(e ComponentEntry) Tile {
	c := e.Component
	tags := splitLabel(c.Label)
	if c.ConsumerOnly {
		tags = append(tags, "consumerOnly")
	}
	if c.ProducerOnly {
		tags = append(tags, "producerOnly")
	}
	support := c.SupportLevel
	if support == "" || c.Deprecated {
		support = "Deprecated"
	}
	return Tile{Kind: Component, Name: c.Name, Title: c.Title, Description: c.Description, Tags: tags, Version: c.Version, Support: support, Provider: c.Provider}
}

func ProcessorTile(e PatternEntry) Tile {
	m := e.Model
	return Tile{Kind: Processor, Name: m.Name, Title: m.Title, Description: m.Description, Tags: splitLabel(m.Label), Support: m.SupportLevel, Provider: m.Provider}
}

func KameletTile(e KameletEntry) Tile {
	var tags []string
	if t := e.Type(); t != "" {
		tags = append(tags, t)
	}
	a := e.Metadata.Annotations
	return Tile{
		Kind: Kamelet, Name: e.Metadata.Name, Title: e.Spec.Definition.Title, Description: e.Spec.Definition.Description,
		Tags: tags, Version: a[annotationVersion], Support: a[annotationSupport], Provider: a[annotationProvider],
	}
}

// Score is the editor's search: the name starting with the term, or holding it, then the title
// and the description holding it.
func Score(t Tile, term string) int {
	term = strings.ToLower(term)
	name := strings.ToLower(t.Name)
	score := 0
	switch {
	case strings.HasPrefix(name, term):
		score += 100
	case strings.Contains(name, term):
		score += 40
	}
	if t.Title != "" && strings.Contains(strings.ToLower(t.Title), term) {
		score += 40
	}
	if t.Description != "" && strings.Contains(strings.ToLower(t.Description), term) {
		score += 10
	}
	return score
}

// Filter keeps the tiles the term matches, that carry every tag given and, when providers are
// given, come from one of them (a tile without provider is from Community), best score first.
func Filter(tiles []Tile, term string, tags, providers []string) []Tile {
	type scored struct {
		tile  Tile
		score int
	}
	var kept []scored
	for _, t := range tiles {
		score := Score(t, term)
		if score <= 0 || !hasAll(t.Tags, tags) {
			continue
		}
		if len(providers) > 0 && !hasAll(providers, []string{orElse(t.Provider, "Community")}) {
			continue
		}
		kept = append(kept, scored{t, score})
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].score != kept[j].score {
			return kept[i].score > kept[j].score
		}
		return kept[i].tile.Name < kept[j].tile.Name
	})
	out := make([]Tile, len(kept))
	for i, k := range kept {
		out[i] = k.tile
	}
	return out
}

func hasAll(have, wanted []string) bool {
	for _, w := range wanted {
		found := false
		for _, h := range have {
			if h == w {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func orElse(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
