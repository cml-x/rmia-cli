package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

// A project uses a schema through a copy: the content of one published version, frozen in its
// resources and read from the classpath. linksFile says where each copy comes from.

const linksFile = "rmia-schemas.json"

const resourcesFolder = "src/main/resources/"

// schemaLink is one copy. FileFingerprint is the one of the file, which differs from the one of
// the published content when a YAML content is written in JSON.
type schemaLink struct {
	BusinessUnit    string   `json:"businessUnit"`
	Schema          string   `json:"schema"`
	Version         string   `json:"version"`
	Type            string   `json:"type"`
	Fingerprint     string   `json:"sha256"`
	File            string   `json:"file"`
	FileFingerprint string   `json:"fileSha256"`
	ReferencedBy    []string `json:"referencedBy,omitempty"`
}

type schemaLinks struct {
	Schemas []schemaLink `json:"schemas"`
}

func readLinks(root string) (schemaLinks, error) {
	var links schemaLinks
	data, err := os.ReadFile(filepath.Join(root, linksFile))
	if errors.Is(err, fs.ErrNotExist) {
		return links, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &links)
	}
	if err != nil {
		return links, fmt.Errorf("%s cannot be read: %w", linksFile, err)
	}
	return links, nil
}

// at gives the link of a file, or nil.
func (l *schemaLinks) at(file string) *schemaLink {
	for i := range l.Schemas {
		if l.Schemas[i].File == file {
			return &l.Schemas[i]
		}
	}
	return nil
}

// of gives the copy a project made of a schema itself, and not for another one.
func (l *schemaLinks) of(schema string) *schemaLink {
	for i := range l.Schemas {
		if l.Schemas[i].Schema == schema && len(l.Schemas[i].ReferencedBy) == 0 {
			return &l.Schemas[i]
		}
	}
	return nil
}

var (
	unsafeInFile = regexp.MustCompile(`[^a-z0-9._-]+`)
	fileEdges    = "-."
)

// safeFileName is the rule of the integration editor for the files it writes.
func safeFileName(name, fallback string) string {
	return orElseText(strings.Trim(unsafeInFile.ReplaceAllString(strings.ToLower(name), "-"), fileEdges), fallback)
}

// schemaFile is where the copy of a schema goes: a contract where the integration editor puts
// it, the others in schemas/.
func schemaFile(name, schemaType string) string {
	folder, extension := "schemas/", map[string]string{"AVRO": ".avsc", "PROTOBUF": ".proto", "GRAPHQL": ".graphql", "XSD": ".xsd", "WSDL": ".wsdl"}[schemaType]
	if schemaType == "OPENAPI" || schemaType == "ASYNCAPI" {
		folder = "api/"
	}
	return resourcesFolder + folder + safeFileName(name, "schema") + orElseText(extension, ".json")
}

// frozen is the content as the project keeps it: a YAML content in JSON, as the integration
// editor writes it, for a YAML file among the resources is read as a route.
func frozen(schemaType, content string) ([]byte, error) {
	if contentTypeOf(schemaType, content) != "application/x-yaml" {
		return []byte(content), nil
	}
	data, err := yaml.YAMLToJSON([]byte(content))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, data, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// publishedSchema is a version a project can copy, with the schemas it refers to.
type publishedSchema struct {
	artifact schemaArtifact
	version  schemaVersion
	content  string
	uses     []publishedReference
}

type publishedReference struct {
	as string
	publishedSchema
}

func readPublished(ctx context.Context, t target, name, version string) (publishedSchema, error) {
	return readPublishedOnce(ctx, t, name, version, nil)
}

func readPublishedOnce(ctx context.Context, t target, name, version string, from []string) (publishedSchema, error) {
	var p publishedSchema
	var err error
	if p.artifact, err = readSchema(ctx, t, name); err != nil {
		return p, err
	}
	if p.version, err = chooseVersion(ctx, t, name, version, true); err != nil {
		return p, err
	}
	switch p.version.State {
	case stateDraft:
		return p, fmt.Errorf("%s %s is a draft, and a project only copies a published version: publish it with rmia schema version publish %s %s", name, p.version.Version, name, p.version.Version)
	case stateDisabled:
		return p, fmt.Errorf("%s %s is disabled: choose another version among those of rmia schema versions %s", name, p.version.Version, name)
	}
	if p.content, err = readContent(ctx, t, name, p.version.Version); err != nil {
		return p, err
	}
	refs, err := readReferences(ctx, t, name, p.version.Version, "outbound")
	if err != nil {
		return p, err
	}
	key := name + " " + p.version.Version
	if slices.Contains(from, key) {
		return p, nil
	}
	for _, r := range refs {
		used, err := readPublishedOnce(ctx, t, r.Schema, r.Version, append(slices.Clone(from), key))
		if err != nil {
			return p, err
		}
		p.uses = append(p.uses, publishedReference{r.As, used})
	}
	return p, nil
}

// referencedFile is where a schema another one refers to goes: at the name the content gives it.
func referencedFile(from, as string) (string, error) {
	name, _, _ := strings.Cut(as, "#")
	file := path.Join(path.Dir(from), name)
	if name == "" || strings.Contains(name, ":") || path.IsAbs(name) || !strings.HasPrefix(file, resourcesFolder) {
		return "", fmt.Errorf("the reference %s cannot be a file of the project: only relative names can", as)
	}
	return file, nil
}

// copySchema adds to the changes the copy of a published version, those of the schemas it refers
// to, and linksFile. The copies the previous version needed and this one does not are removed. It
// gives the file of the schema.
func copySchema(root, businessUnit string, p publishedSchema, changes edit) (string, error) {
	links, err := readLinks(root)
	if err != nil {
		return "", err
	}
	main := schemaFile(p.artifact.ID, p.artifact.Type)
	if known := links.of(p.artifact.ID); known != nil {
		main = known.File
	}
	written := map[string]schemaLink{}
	var add func(p publishedSchema, file string, by string, content []byte) error
	add = func(p publishedSchema, file, by string, content []byte) error {
		link := schemaLink{
			BusinessUnit: businessUnit, Schema: p.artifact.ID, Version: p.version.Version, Type: p.artifact.Type,
			Fingerprint: fingerprint([]byte(p.content)), File: file, FileFingerprint: fingerprint(content),
		}
		if by != "" {
			link.ReferencedBy = []string{by}
		}
		if twice, ok := written[file]; ok {
			if twice.FileFingerprint != link.FileFingerprint {
				return fmt.Errorf("two schemas want the same file %s: %s %s and %s %s", file, twice.Schema, twice.Version, link.Schema, link.Version)
			}
			return nil
		}
		written[file] = link
		for _, used := range p.uses {
			to, err := referencedFile(file, used.as)
			if err != nil {
				return err
			}
			if err := add(used.publishedSchema, to, main, []byte(used.content)); err != nil {
				return err
			}
		}
		return nil
	}
	content, err := frozen(p.artifact.Type, p.content)
	if err != nil {
		return "", fmt.Errorf("the content of %s %s cannot be read: %w", p.artifact.ID, p.version.Version, err)
	}
	if err := add(p, main, "", content); err != nil {
		return "", err
	}

	contents := map[string][]byte{main: content}
	var collect func(p publishedSchema, file string)
	collect = func(p publishedSchema, file string) {
		for _, used := range p.uses {
			to, _ := referencedFile(file, used.as)
			if _, done := contents[to]; !done {
				contents[to] = []byte(used.content)
				collect(used.publishedSchema, to)
			}
		}
	}
	collect(p, main)

	kept := schemaLinks{Schemas: []schemaLink{}}
	for _, link := range links.Schemas {
		others := slices.DeleteFunc(slices.Clone(link.ReferencedBy), func(by string) bool { return by == main })
		now, again := written[link.File]
		switch {
		case again:
			if err := unchangedCopy(root, link); err != nil {
				return "", err
			}
			if len(others) > 0 && now.FileFingerprint != link.FileFingerprint {
				return "", fmt.Errorf("%s is also used by %s, which needs %s %s", link.File, strings.Join(others, ", "), link.Schema, link.Version)
			}
			if len(link.ReferencedBy) == 0 && len(now.ReferencedBy) > 0 {
				now.ReferencedBy = nil
			} else if len(now.ReferencedBy) > 0 {
				now.ReferencedBy = append(others, main)
			}
			written[link.File] = now
		case len(others) < len(link.ReferencedBy) && len(others) == 0:
			if err := unchangedCopy(root, link); err != nil {
				return "", err
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(link.File))); err == nil {
				changes[link.File] = nil
			}
		default:
			link.ReferencedBy = others
			kept.Schemas = append(kept.Schemas, link)
		}
	}
	for file, link := range written {
		if links.at(file) == nil {
			now, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
			if err == nil && !bytes.Equal(now, contents[file]) {
				return "", fmt.Errorf("%s exists in the project and is not a copy rmia made: rename or remove it with rmia project write first", file)
			}
		}
		if err := changes.put(file, contents[file]); err != nil {
			return "", err
		}
		kept.Schemas = append(kept.Schemas, link)
	}
	slices.SortFunc(kept.Schemas, func(a, b schemaLink) int { return strings.Compare(a.File, b.File) })
	data, err := json.MarshalIndent(kept, "", "  ")
	if err != nil {
		return "", err
	}
	return main, changes.put(linksFile, append(data, '\n'))
}

// unchangedCopy refuses to replace or remove a copy changed by hand since it was made.
func unchangedCopy(root string, link schemaLink) error {
	now, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(link.File)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fingerprint(now) != link.FileFingerprint {
		return fmt.Errorf("%s was changed in the project since it was copied from %s %s: publish the change as a new version of the schema, or remove the file with rmia project write, then try again", link.File, link.Schema, link.Version)
	}
	return nil
}

func newProjectSchemaCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schema",
		Short: "Copy a published schema into a project, and follow its versions",
		Long: `A project keeps its own copy of the schemas it uses: the content of one published version, in its
resources, which its routes read from the classpath. A new version of the schema changes nothing in
the project until it is asked for. ` + linksFile + `, at the top of the project, says which schema, which
version and which fingerprint each copy comes from.`,
		Example: `  rmia project schema link orders invoice
  rmia project schema update orders invoice --version 1.1.0`,
	}
	cmd.AddCommand(newProjectSchemaLinkCommand(d), newProjectSchemaUpdateCommand(d))
	return cmd
}

// commitFlags are where and how a command commits what it writes in a project.
type commitFlags struct{ message, branch string }

func (f *commitFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&f.message, "message", "m", "", "message of the commit (default: what the commit does)")
	cmd.Flags().StringVar(&f.branch, "branch", "", "branch to commit on (default: the default branch of the project)")
}

func newProjectSchemaLinkCommand(d Deps) *cobra.Command {
	var s scope
	var version string
	var in commitFlags
	cmd := &cobra.Command{
		Use:   "link <project> <schema>",
		Short: "Copy a published schema into a project",
		Long: `Copies the content of a published version into the resources of the project, with the schemas it
refers to, and records them in ` + linksFile + `, in one commit. An OpenAPI or AsyncAPI contract goes to
src/main/resources/api, the other schemas to src/main/resources/schemas; a content in YAML is
written in JSON. A draft is refused.

Needs:    rmia login; rmia set-bu or --business-unit; the project; a published version of the schema.
Writes:   one commit on the branch of the project.
Prints:   one line per file, then the commit.
Again:    safe; with the same version, nothing is sent. Another version is for rmia project schema update.
Next:     rmia route from-schema <project> <schema> for the routes of an OpenAPI contract, or rmia project write to use the file in a route, by its name on the classpath, such as schemas/invoice.avsc.`,
		Example: `  rmia project schema link orders invoice
  rmia project schema link orders invoice --version 1.0.0`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			return changeCopy(cmd, t, args[0], args[1], version, in, func(known *schemaLink, asked string) error {
				if known != nil && known.Version != asked {
					return fmt.Errorf("%s already has %s %s: replace it with rmia project schema update %s %s", args[0], args[1], known.Version, args[0], args[1])
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "version to copy (default: the last published)")
	in.bind(cmd)
	s.bindBusinessUnit(cmd)
	return cmd
}

func newProjectSchemaUpdateCommand(d Deps) *cobra.Command {
	var s scope
	var version string
	var in commitFlags
	cmd := &cobra.Command{
		Use:   "update <project> <schema>",
		Short: "Replace the copy of a schema in a project by another published version",
		Long: `Replaces the copy the project has by the content of another published version, the last one unless
--version is given, with the schemas it refers to, in one commit. The routes are not changed. A copy
changed by hand in the project is not replaced.

Needs:    rmia login; rmia set-bu or --business-unit; a copy, from rmia project schema link.
Writes:   one commit on the branch of the project.
Prints:   one line per file, then the commit.
Again:    safe; with the version the project has, nothing is sent.
Next:     rmia route from-schema <project> <schema>, to add the routes of the new operations of an OpenAPI contract.`,
		Example: `  rmia project schema update orders invoice
  rmia project schema update orders invoice --version 1.1.0 -m "Follow the invoice 1.1.0"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			return changeCopy(cmd, t, args[0], args[1], version, in, func(known *schemaLink, _ string) error {
				if known == nil {
					return fmt.Errorf("%s has no copy of %s: make one with rmia project schema link %s %s", args[0], args[1], args[0], args[1])
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "version to copy (default: the last published)")
	in.bind(cmd)
	s.bindBusinessUnit(cmd)
	return cmd
}

func changeCopy(cmd *cobra.Command, t target, name, schema, version string, in commitFlags, accept func(known *schemaLink, asked string) error) error {
	ctx := cmd.Context()
	repo, at, err := branchOf(ctx, t, name, in.branch)
	if err != nil {
		return err
	}
	p, err := readPublished(ctx, t, schema, version)
	if err != nil {
		return err
	}
	root, done, err := checkout(ctx, t, repo, name, at)
	defer done()
	if err != nil {
		return err
	}
	links, err := readLinks(root)
	if err != nil {
		return err
	}
	if err := accept(links.of(schema), p.version.Version); err != nil {
		return err
	}
	changes := edit{}
	if _, err := copySchema(root, t.businessUnit, p, changes); err != nil {
		return err
	}
	message := orElseText(in.message, fmt.Sprintf("Copy the schema %s %s", schema, p.version.Version))
	return commitEdit(ctx, t, repo, name, at, message, changes, cmd)
}
