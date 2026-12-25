package pom

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// Need is a dependency, as groupId:artifactId, with the file that needs it first.
type Need struct{ ID, From string }

// Missing is what a pom.xml lacks. Elsewhere tells one that may get dependencies in another way:
// it is kept by hand, or it has a parent.
type Missing struct {
	Dependencies []Need
	Telemetry    []string
	// Health tells that nothing answers the health checks of the platform.
	Health    bool
	Elsewhere bool
}

// telemetry sends the metrics and the traces to RMIA Observe.
var telemetry = []string{
	quarkusGroup + ":camel-quarkus-opentelemetry2", quarkusGroup + ":camel-quarkus-micrometer",
	"io.quarkus:quarkus-micrometer-opentelemetry",
}

const health = quarkusGroup + ":camel-quarkus-observability-services"

// brings are the dependencies another one brings with it, by artifactId.
var brings = map[string][]string{
	"camel-quarkus-rest":         {"camel-quarkus-platform-http"},
	"camel-quarkus-rest-openapi": {"camel-quarkus-rest", "camel-quarkus-platform-http"},
}

var hasParent = regexp.MustCompile(`<parent>`)

// Lacks compares the pom.xml of the project in root with what its sources and .camel.json need.
func Lacks(root string) (Missing, error) {
	var m Missing
	c, err := loadCatalog()
	if err != nil {
		return m, err
	}
	content, err := os.ReadFile(filepath.Join(root, File))
	if err != nil {
		return m, err
	}
	l, err := read(content)
	if err != nil {
		return m, err
	}
	manifest, err := os.ReadFile(filepath.Join(root, Manifest))
	if errors.Is(err, os.ErrNotExist) {
		manifest, err = []byte("{}"), nil
	}
	if err != nil {
		return m, err
	}
	wanted, _, err := c.wanted(root, manifest)
	m.Elsewhere = hasParent.Match(content)
	if errors.Is(err, ErrOwnPom) {
		m.Elsewhere = true
		wanted, _, err = c.wanted(root, []byte("{}"))
	}
	if err != nil {
		return m, err
	}
	have := map[string]bool{}
	for _, d := range l.dependencies {
		have[d.id()] = true
		if d.GroupID == quarkusGroup {
			for _, other := range brings[d.ArtifactID] {
				have[quarkusGroup+":"+other] = true
			}
		}
	}
	for _, d := range wanted {
		if !have[d.id()] {
			m.Dependencies = append(m.Dependencies, Need{d.id(), d.from})
			have[d.id()] = true
		}
	}
	for _, id := range telemetry {
		if !have[id] {
			m.Telemetry = append(m.Telemetry, id)
		}
	}
	m.Health = !have[health]
	return m, nil
}

// KnowsComponent says whether the build finds the dependency of a component.
func KnowsComponent(scheme string) bool {
	c, err := loadCatalog()
	return err == nil && c.component(scheme) != nil
}
