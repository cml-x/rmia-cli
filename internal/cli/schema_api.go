package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/platform"
)

// The schemas of a business unit are kept by the schema registry, which the project service
// opens at /assets/v1/<business unit>/schemas. The identifiers the registry gives to its
// contents, its versions and its groups are not shown.

const (
	stateDraft      = "DRAFT"
	stateEnabled    = "ENABLED"
	stateDeprecated = "DEPRECATED"
	stateDisabled   = "DISABLED"
)

var schemaTypes = []string{"OPENAPI", "ASYNCAPI", "JSON", "AVRO", "PROTOBUF", "GRAPHQL", "XSD", "WSDL"}

const schemaTypesAre = "OPENAPI, ASYNCAPI, JSON (JSON Schema), AVRO, PROTOBUF, GRAPHQL, XSD or WSDL"

var schemaName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// schemaVersion is a version as the registry gives it; ContentID never leaves the command.
type schemaVersion struct {
	Version     string            `json:"version"`
	State       string            `json:"state"`
	Description string            `json:"description"`
	Labels      map[string]string `json:"labels"`
	CreatedOn   string            `json:"createdOn"`
	ModifiedOn  string            `json:"modifiedOn"`
	ContentID   int64             `json:"contentId"`
}

type schemaArtifact struct {
	ID          string            `json:"artifactId"`
	Name        string            `json:"name"`
	Type        string            `json:"artifactType"`
	Description string            `json:"description"`
	Labels      map[string]string `json:"labels"`
	CreatedOn   string            `json:"createdOn"`
	ModifiedOn  string            `json:"modifiedOn"`
	Latest      *schemaVersion    `json:"latestVersion"`
}

type versionView struct {
	Version     string            `json:"version"`
	State       string            `json:"state"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	CreatedOn   string            `json:"createdOn,omitempty"`
	ModifiedOn  string            `json:"modifiedOn,omitempty"`
}

func (v schemaVersion) view() versionView {
	return versionView{v.Version, v.State, v.Description, v.Labels, v.CreatedOn, v.ModifiedOn}
}

type schemaView struct {
	Name        string            `json:"name"`
	Title       string            `json:"title,omitempty"`
	Type        string            `json:"type"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	CreatedOn   string            `json:"createdOn,omitempty"`
	ModifiedOn  string            `json:"modifiedOn,omitempty"`
	Latest      *versionView      `json:"latestVersion,omitempty"`
}

func (a schemaArtifact) view() schemaView {
	v := schemaView{Name: a.ID, Title: a.Name, Type: a.Type, Description: a.Description, Labels: a.Labels, CreatedOn: a.CreatedOn, ModifiedOn: a.ModifiedOn}
	if a.Latest != nil {
		latest := a.Latest.view()
		v.Latest = &latest
	}
	return v
}

// schemaReference is another schema a content uses, As being the name the content gives it.
type schemaReference struct {
	Schema  string `json:"schema"`
	Version string `json:"version"`
	As      string `json:"as,omitempty"`
}

type registryReference struct {
	Group   string `json:"groupId"`
	Schema  string `json:"artifactId"`
	Version string `json:"version"`
	Name    string `json:"name"`
}

func (t target) registryReferences(refs []schemaReference) []registryReference {
	out := make([]registryReference, 0, len(refs))
	for _, r := range refs {
		out = append(out, registryReference{t.businessUnit, r.Schema, r.Version, r.As})
	}
	return out
}

func (t target) schemas(format string, args ...any) string {
	return t.path("/assets/v1/%s", t.businessUnit) + t.path(format, args...)
}

func isStatus(err error, status int) bool {
	var apiErr *platform.APIError
	return errors.As(err, &apiErr) && apiErr.Status == status
}

func checkSchemaName(name string) error {
	if len(name) > 200 || !schemaName.MatchString(name) {
		return fmt.Errorf("%q is not a schema name: it starts with a letter or a digit, then letters, digits, dashes, dots and underscores, 200 characters at most", name)
	}
	return nil
}

func schemaTypeOf(given string) (string, error) {
	upper := strings.ToUpper(strings.TrimSpace(given))
	if !slices.Contains(schemaTypes, upper) {
		return "", fmt.Errorf("--type is %s", schemaTypesAre)
	}
	return upper, nil
}

// findSchema gives nil for a schema that does not exist.
func findSchema(ctx context.Context, t target, name string) (*schemaArtifact, error) {
	var a schemaArtifact
	err := t.call(ctx, http.MethodGet, t.schemas("/schemas/%s", name), nil, &a)
	if isStatus(err, http.StatusNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func noSchema(name string) error {
	return fmt.Errorf("no schema %s in the business unit: rmia schema list gives them", name)
}

func readSchema(ctx context.Context, t target, name string) (schemaArtifact, error) {
	a, err := findSchema(ctx, t, name)
	if err != nil {
		return schemaArtifact{}, err
	}
	if a == nil {
		return schemaArtifact{}, noSchema(name)
	}
	return *a, nil
}

// listVersions gives the versions of a schema, the last created first.
func listVersions(ctx context.Context, t target, name, query, state string, page, size int) ([]schemaVersion, int, error) {
	q := url.Values{"orderby": {"globalId"}, "order": {"desc"}, "offset": {strconv.Itoa((page - 1) * size)}, "limit": {strconv.Itoa(size)}}
	if query != "" {
		q.Set("q", query)
	}
	if state != "" {
		q.Set("state", state)
	}
	var answer struct {
		Versions []schemaVersion `json:"versions"`
		Count    int             `json:"count"`
	}
	err := t.call(ctx, http.MethodGet, t.schemas("/schemas/%s/versions", name)+"?"+q.Encode(), nil, &answer)
	if isStatus(err, http.StatusNotFound) {
		return nil, 0, noSchema(name)
	}
	return answer.Versions, answer.Count, err
}

func allVersions(ctx context.Context, t target, name string) ([]schemaVersion, error) {
	var all []schemaVersion
	for page := 1; ; page++ {
		versions, count, err := listVersions(ctx, t, name, "", "", page, 100)
		if err != nil {
			return nil, err
		}
		all = append(all, versions...)
		if len(versions) == 0 || len(all) >= count {
			return all, nil
		}
	}
}

func readVersion(ctx context.Context, t target, name, version string) (schemaVersion, error) {
	var v schemaVersion
	err := t.call(ctx, http.MethodGet, t.schemas("/schemas/%s/versions/%s", name, version), nil, &v)
	if isStatus(err, http.StatusNotFound) {
		return v, fmt.Errorf("no version %s of the schema %s: rmia schema versions %s gives them", version, name, name)
	}
	return v, err
}

// chooseVersion gives the version asked for or, without one, the last published, then the last
// deprecated and, unless only what is published will do, the last of all.
func chooseVersion(ctx context.Context, t target, name, asked string, publishedOnly bool) (schemaVersion, error) {
	if asked != "" {
		return readVersion(ctx, t, name, asked)
	}
	states := []string{stateEnabled, stateDeprecated}
	if !publishedOnly {
		states = append(states, "")
	}
	for _, state := range states {
		versions, _, err := listVersions(ctx, t, name, "", state, 1, 1)
		if err != nil {
			return schemaVersion{}, err
		}
		if len(versions) > 0 {
			return versions[0], nil
		}
	}
	// The registry answers a search on an unknown schema with an empty list.
	if _, err := readSchema(ctx, t, name); err != nil {
		return schemaVersion{}, err
	}
	if publishedOnly {
		return schemaVersion{}, fmt.Errorf("the schema %s has no published version: rmia schema versions %s gives its drafts, rmia schema version publish publishes one", name, name)
	}
	return schemaVersion{}, fmt.Errorf("the schema %s has no version", name)
}

func readContent(ctx context.Context, t target, name, version string) (string, error) {
	content, _, err := t.api.Text(ctx, t.schemas("/schemas/%s/versions/%s/content", name, version), t.businessUnit)
	return content, err
}

func readReferences(ctx context.Context, t target, name, version, direction string) ([]schemaReference, error) {
	var answer struct {
		References []registryReference `json:"references"`
	}
	if err := t.call(ctx, http.MethodGet, t.schemas("/schemas/%s/versions/%s/references", name, version)+"?direction="+direction, nil, &answer); err != nil {
		return nil, err
	}
	refs := []schemaReference{}
	for _, r := range answer.References {
		if r.Group == "" || r.Group == t.businessUnit {
			refs = append(refs, schemaReference{r.Schema, r.Version, r.Name})
		}
	}
	return refs, nil
}

// usersOf gives the versions of other schemas that refer to one of the versions, each once.
func usersOf(ctx context.Context, t target, name string, versions []schemaVersion) ([]schemaReference, error) {
	var users []schemaReference
	for _, v := range versions {
		refs, err := readReferences(ctx, t, name, v.Version, "inbound")
		if err != nil {
			return nil, err
		}
		for _, r := range refs {
			r.As = ""
			if r.Schema != name && !slices.Contains(users, r) {
				users = append(users, r)
			}
		}
	}
	return users, nil
}

func namesOf(refs []schemaReference) string {
	names := make([]string, len(refs))
	for i, r := range refs {
		names[i] = r.Schema + " " + r.Version
	}
	return strings.Join(names, ", ")
}

func contentTypeOf(schemaType, content string) string {
	switch schemaType {
	case "PROTOBUF":
		return "application/x-protobuf"
	case "GRAPHQL":
		return "application/graphql"
	case "XSD", "WSDL":
		return "application/xml"
	}
	if json.Valid([]byte(content)) {
		return "application/json"
	}
	return "application/x-yaml"
}

func fingerprint(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// contentFlags are the options of the commands that send a content.
type contentFlags struct {
	file       string
	references []string
}

func (c *contentFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&c.file, "file", "", "file that holds the whole content of the schema")
	requireFlags(cmd, "file")
	cmd.Flags().StringArrayVar(&c.references, "reference", nil, "another schema the content uses, as <name in the content>=<schema>@<version>; repeat it for several")
}

func (c *contentFlags) read() (string, []schemaReference, error) {
	data, err := os.ReadFile(c.file)
	if err != nil {
		return "", nil, err
	}
	if !utf8.Valid(data) {
		return "", nil, errors.New("the content of a schema is a text in UTF-8")
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", nil, errors.New("the content of the schema is empty")
	}
	var refs []schemaReference
	for _, given := range c.references {
		as, to, ok := strings.Cut(given, "=")
		name, version, versioned := strings.Cut(to, "@")
		if !ok || !versioned || as == "" || name == "" || version == "" {
			return "", nil, fmt.Errorf("--reference %s: give <name in the content>=<schema>@<version>", given)
		}
		refs = append(refs, schemaReference{Schema: name, Version: version, As: as})
	}
	return string(data), refs, nil
}

type schemaProblem struct {
	Description string `json:"description"`
	Context     string `json:"context,omitempty"`
}

func (p schemaProblem) line() string {
	if p.Context == "" || p.Context == "/" {
		return p.Description
	}
	return p.Description + " (" + p.Context + ")"
}

type schemaCheck struct {
	Valid         bool            `json:"valid"`
	Problems      []schemaProblem `json:"problems"`
	Validity      string          `json:"validity"`
	Compatibility string          `json:"compatibility"`
	ComparedWith  []string        `json:"comparedWith"`
}

func (c schemaCheck) refusal() error {
	if c.Valid {
		return nil
	}
	var b strings.Builder
	b.WriteString("the content is refused, nothing is published")
	for _, p := range c.Problems {
		b.WriteString("\n- " + p.line())
	}
	return errors.New(b.String())
}

func checkContent(ctx context.Context, t target, name, schemaType, content string, refs []schemaReference) (schemaCheck, error) {
	var answer schemaCheck
	err := t.call(ctx, http.MethodPost, t.schemas("/schema-checks"), map[string]any{
		"artifactId": name, "artifactType": schemaType, "content": content,
		"contentType": contentTypeOf(schemaType, content), "references": t.registryReferences(refs),
	}, &answer)
	return answer, err
}

var lastNumber = regexp.MustCompile(`^(.*?)(\d+)$`)

// nextVersion adds one to the last number of a version, as the console proposes it.
func nextVersion(version string) string {
	if m := lastNumber.FindStringSubmatch(version); m != nil {
		if n, err := strconv.Atoi(m[2]); err == nil {
			return m[1] + strconv.Itoa(n+1)
		}
	}
	return version + ".1"
}

const firstVersion = "1.0.0"

// newVersionOf gives the number of a version to create: the one asked for, which must be free,
// or the one after the last created.
func newVersionOf(ctx context.Context, t target, name, asked string) (string, error) {
	versions, err := allVersions(ctx, t, name)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, v := range versions {
		taken[v.Version] = true
	}
	switch {
	case asked != "" && taken[asked]:
		return "", fmt.Errorf("the schema %s already has a version %s: give another number, or none for the next one", name, asked)
	case asked != "":
		return asked, nil
	case len(versions) == 0:
		return firstVersion, nil
	}
	next := nextVersion(versions[0].Version)
	for taken[next] {
		next = nextVersion(next)
	}
	return next, nil
}

func labelsOf(given []string) (map[string]string, error) {
	labels := map[string]string{}
	for _, label := range given {
		key, value, _ := strings.Cut(label, "=")
		if strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("--label %q: give <key>=<value>", label)
		}
		labels[key] = value
	}
	return labels, nil
}
