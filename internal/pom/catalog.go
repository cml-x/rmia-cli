package pom

import (
	_ "embed"
	"sort"
	"strings"
	"sync"

	"sigs.k8s.io/yaml"
)

// The catalog of the version of template.xml, which the generator of @orsetra/camel-pom-gen makes.
//
//go:embed camel-catalog-3.39.1.yaml
var catalogYAML []byte

type coordinates struct {
	GroupID    string `json:"groupId"`
	ArtifactID string `json:"artifactId"`
}

func (c coordinates) id() string { return c.GroupID + ":" + c.ArtifactID }

type artifact struct {
	coordinates
	Schemes []struct {
		ID string `json:"id"`
	} `json:"schemes"`
	DataFormats  []string      `json:"dataformats"`
	Languages    []string      `json:"languages"`
	JavaTypes    []string      `json:"javaTypes"`
	Dependencies []coordinates `json:"dependencies"`
}

// isCore tells the core of the runtime, which the DSL loaders bring.
func (a *artifact) isCore() bool {
	return a.ArtifactID == "camel-quarkus-core" || a.ArtifactID == "camel-core"
}

type catalog struct {
	artifacts    map[string]*artifact
	schemes      map[string]*artifact
	formats      map[string]*artifact
	types        map[string]*artifact
	byLanguage   map[string]*artifact
	languages    map[string]bool
	loaders      map[string]string
	capabilities map[string][]string
}

var loadCatalog = sync.OnceValues(func() (*catalog, error) {
	var raw struct {
		Spec struct {
			Runtime struct {
				Capabilities map[string]struct {
					Dependencies []coordinates `json:"dependencies"`
				} `json:"capabilities"`
			} `json:"runtime"`
			Artifacts map[string]*artifact   `json:"artifacts"`
			Loaders   map[string]coordinates `json:"loaders"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(catalogYAML, &raw); err != nil {
		return nil, err
	}
	c := &catalog{
		artifacts: raw.Spec.Artifacts, schemes: map[string]*artifact{}, formats: map[string]*artifact{},
		types: map[string]*artifact{}, byLanguage: map[string]*artifact{}, languages: map[string]bool{},
		loaders: map[string]string{}, capabilities: map[string][]string{},
	}
	names := make([]string, 0, len(c.artifacts))
	for name := range c.artifacts {
		names = append(names, name)
	}
	sort.Strings(names)
	// The first artifact that offers something is the one taken, in the order of the catalog.
	first := func(index map[string]*artifact, key string, a *artifact) {
		if _, taken := index[key]; !taken {
			index[key] = a
		}
	}
	for _, name := range names {
		a := c.artifacts[name]
		for _, s := range a.Schemes {
			first(c.schemes, strings.ToLower(s.ID), a)
		}
		for _, f := range a.DataFormats {
			first(c.formats, f, a)
		}
		for _, t := range a.JavaTypes {
			first(c.types, t, a)
		}
		for _, l := range a.Languages {
			first(c.byLanguage, l, a)
			if !a.isCore() {
				c.languages[l] = true
			}
		}
	}
	for name, l := range raw.Spec.Loaders {
		c.loaders[name] = l.id()
	}
	for name, capability := range raw.Spec.Runtime.Capabilities {
		for _, d := range capability.Dependencies {
			c.capabilities[name] = append(c.capabilities[name], d.id())
		}
	}
	return c, nil
})

func (c *catalog) component(scheme string) *artifact {
	scheme = strings.ToLower(scheme)
	for _, a := range []*artifact{c.schemes[scheme], c.artifacts["camel-quarkus-"+scheme], c.artifacts["camel-k-"+scheme]} {
		if a != nil {
			return a
		}
	}
	return nil
}

// language prefers the artifact named after the language: the catalog lists groovy under
// camel-quarkus-zookeeper-master as well.
func (c *catalog) language(name string) *artifact {
	if a := c.artifacts["camel-quarkus-"+strings.ToLower(name)]; a != nil {
		for _, l := range a.Languages {
			if l == name {
				return a
			}
		}
	}
	return c.byLanguage[name]
}
