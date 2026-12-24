package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newSchemaCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schema",
		Short: "Read, check and publish the schemas and contracts of a business unit",
		Long: `A schema describes what an API or a message carries: an OpenAPI or AsyncAPI contract, a JSON
Schema, an Avro or Protobuf schema. These commands do what the Schemas pages of the console do.
A schema has versions. A version is a draft while it is written; once published, its content
never changes again, and projects can copy it.`,
		Example: `  rmia schema list --type OPENAPI
  rmia schema show orders
  rmia schema check orders --file ./orders.yaml
  rmia schema publish orders --file ./orders.yaml`,
	}
	cmd.AddCommand(
		newSchemaListCommand(d), newSchemaShowCommand(d), newSchemaVersionsCommand(d), newSchemaReferencesCommand(d),
		newSchemaCheckCommand(d), newSchemaPublishCommand(d), newSchemaCreateCommand(d),
		newSchemaVersionCommand(d), newSchemaDraftCommand(d), newSchemaMetadataCommand(d),
		newSchemaRulesCommand(d), newSchemaDeleteCommand(d),
	)
	return cmd
}

// schemaRun is the work of a schema command: what it answers in JSON, and as a text.
type schemaRun func(ctx context.Context, t target, args []string) (v any, text func(w io.Writer), err error)

// inSchemas completes a command that acts in a business unit and prints one answer.
func inSchemas(d Deps, cmd *cobra.Command, args cobra.PositionalArgs, run schemaRun) *cobra.Command {
	var s scope
	var out outputFlag
	cmd.Args = args
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if _, err := out.json(); err != nil {
			return err
		}
		t, err := s.inUnit(d)
		if err != nil {
			return err
		}
		v, text, err := run(cmd.Context(), t, args)
		if err != nil {
			return err
		}
		w := cmd.OutOrStdout()
		return out.print(w, v, func() { text(w) })
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func checkPage(page, size int) error {
	if page < 1 || size < 1 || size > 100 {
		return errors.New("--page starts at 1 and --page-size goes from 1 to 100")
	}
	return nil
}

func newSchemaListCommand(d Deps) *cobra.Command {
	var query, schemaType string
	var labels []string
	var page, size int
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List and search the schemas of the business unit",
		Long: `Lists the schemas of the business unit by name, with their type and the version created last.
-q keeps those whose title holds a text, --type those of a type, --label those that carry a label.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one line per schema, then the total; with -o json, the schemas and the total.
Next:     rmia schema show <name>.`,
		Example: `  rmia schema list
  rmia schema list --type AVRO -q order
  rmia schema list --label domain:sales -o json`,
	}
	cmd.Flags().StringVarP(&query, "query", "q", "", "keep the schemas whose title holds this text")
	cmd.Flags().StringVar(&schemaType, "type", "", "keep one type: "+schemaTypesAre)
	cmd.Flags().StringArrayVar(&labels, "label", nil, "keep the schemas that carry this label, as <key> or <key>:<value>; repeat it to ask for several")
	pageFlags(cmd, &page, &size, 100)
	return inSchemas(d, cmd, cobra.NoArgs, func(ctx context.Context, t target, _ []string) (any, func(io.Writer), error) {
		if err := checkPage(page, size); err != nil {
			return nil, nil, err
		}
		q := url.Values{
			"expand": {"latestVersion"}, "orderby": {"artifactId"}, "order": {"asc"},
			"offset": {strconv.Itoa((page - 1) * size)}, "limit": {strconv.Itoa(size)},
		}
		if query != "" {
			q.Set("q", query)
		}
		if schemaType != "" {
			known, err := schemaTypeOf(schemaType)
			if err != nil {
				return nil, nil, err
			}
			q.Set("type", known)
		}
		for _, label := range labels {
			q.Add("label", label)
		}
		var answer struct {
			Artifacts []schemaArtifact `json:"artifacts"`
			Count     int              `json:"count"`
		}
		if err := t.call(ctx, http.MethodGet, t.schemas("/schemas")+"?"+q.Encode(), nil, &answer); err != nil {
			return nil, nil, err
		}
		schemas := make([]schemaView, len(answer.Artifacts))
		for i, a := range answer.Artifacts {
			schemas[i] = a.view()
		}
		return map[string]any{"total": answer.Count, "schemas": schemas}, func(w io.Writer) {
			tw := table(w)
			fmt.Fprintln(tw, "NAME\tTYPE\tVERSION\tSTATE\tTITLE")
			for _, s := range schemas {
				version, state := "", ""
				if s.Latest != nil {
					version, state = s.Latest.Version, strings.ToLower(s.Latest.State)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Name, s.Type, orDash(version), orDash(state), orDash(s.Title))
			}
			tw.Flush()
			fmt.Fprintf(w, "%d schemas in all\n", answer.Count)
		}, nil
	})
}

func newSchemaShowCommand(d Deps) *cobra.Command {
	var version string
	var noContent bool
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Show a schema: its type, one version, its content and its references",
		Long: `Shows a schema and one of its versions: the one of --version, or else the last published, or the
last draft when none is published. The content is given whole, with its SHA-256 fingerprint, the
schemas it refers to and the versions of other schemas that refer to it. A disabled version is
shown without its content.

The platform does not know which projects hold a copy of the schema: they are not listed.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   the schema, then its content; with -o json, both in one object.
Next:     rmia schema versions <name>, or rmia schema draft update <name> <version> on a draft.`,
		Example: `  rmia schema show orders
  rmia schema show orders --version 1.2.0 --no-content`,
	}
	cmd.Flags().StringVar(&version, "version", "", "version to show (default: the last published)")
	cmd.Flags().BoolVar(&noContent, "no-content", false, "leave the content out")
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		a, err := readSchema(ctx, t, args[0])
		if err != nil {
			return nil, nil, err
		}
		v, err := chooseVersion(ctx, t, a.ID, version, false)
		if err != nil {
			return nil, nil, err
		}
		content := ""
		if v.State != stateDisabled {
			if content, err = readContent(ctx, t, a.ID, v.Version); err != nil {
				return nil, nil, err
			}
		}
		uses, usedBy, err := bothReferences(ctx, t, a.ID, v.Version)
		if err != nil {
			return nil, nil, err
		}
		answer := struct {
			schemaView
			Version     versionView       `json:"version"`
			Fingerprint string            `json:"sha256,omitempty"`
			Uses        []schemaReference `json:"uses"`
			UsedBy      []schemaReference `json:"usedBy"`
			Content     string            `json:"content,omitempty"`
		}{schemaView: a.view(), Version: v.view(), Uses: uses, UsedBy: usedBy}
		if content != "" {
			answer.Fingerprint = fingerprint([]byte(content))
		}
		if !noContent {
			answer.Content = content
		}
		return answer, func(w io.Writer) {
			fmt.Fprintf(w, "%s, %s, version %s (%s)\n", a.ID, a.Type, v.Version, strings.ToLower(v.State))
			for _, line := range [][2]string{
				{"Title", a.Name}, {"Description", a.Description}, {"SHA-256", answer.Fingerprint},
				{"Refers to", namesOf(uses)}, {"Referred to by", namesOf(usedBy)},
			} {
				if line[1] != "" {
					fmt.Fprintf(w, "%s: %s\n", line[0], line[1])
				}
			}
			if answer.Content != "" {
				fmt.Fprintf(w, "\n%s\n", strings.TrimRight(answer.Content, "\n"))
			}
		}, nil
	})
}

func newSchemaVersionsCommand(d Deps) *cobra.Command {
	var query, state string
	var page, size int
	cmd := &cobra.Command{
		Use:   "versions <name>",
		Short: "List the versions of a schema, the last created first",
		Long: `Lists the versions of a schema with their state: draft, enabled (published), deprecated (still
readable, no longer advised) or disabled (its content is no longer given).

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one line per version, then the total; with -o json, the versions and the total.
Next:     rmia schema show <name> --version <version>.`,
		Example: `  rmia schema versions orders
  rmia schema versions orders --state enabled -o json`,
	}
	cmd.Flags().StringVarP(&query, "query", "q", "", "keep the versions whose number or description holds this text")
	cmd.Flags().StringVar(&state, "state", "", "keep one state: draft, enabled, deprecated or disabled")
	pageFlags(cmd, &page, &size, 100)
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		if err := checkPage(page, size); err != nil {
			return nil, nil, err
		}
		wanted := strings.ToUpper(state)
		if state != "" && !contains([]string{stateDraft, stateEnabled, stateDeprecated, stateDisabled}, wanted) {
			return nil, nil, errors.New("--state is draft, enabled, deprecated or disabled")
		}
		found, count, err := listVersions(ctx, t, args[0], query, wanted, page, size)
		if err == nil && count == 0 {
			_, err = readSchema(ctx, t, args[0])
		}
		if err != nil {
			return nil, nil, err
		}
		versions := make([]versionView, len(found))
		for i, v := range found {
			versions[i] = v.view()
		}
		return map[string]any{"schema": args[0], "total": count, "versions": versions}, func(w io.Writer) {
			tw := table(w)
			fmt.Fprintln(tw, "VERSION\tSTATE\tCREATED\tDESCRIPTION")
			for _, v := range versions {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", v.Version, strings.ToLower(v.State), orDash(v.CreatedOn), orDash(v.Description))
			}
			tw.Flush()
			fmt.Fprintf(w, "%d versions in all\n", count)
		}, nil
	})
}

func bothReferences(ctx context.Context, t target, name, version string) (uses, usedBy []schemaReference, err error) {
	if uses, err = readReferences(ctx, t, name, version, "outbound"); err != nil {
		return nil, nil, err
	}
	usedBy, err = readReferences(ctx, t, name, version, "inbound")
	return uses, usedBy, err
}

func newSchemaReferencesCommand(d Deps) *cobra.Command {
	var version string
	cmd := &cobra.Command{
		Use:   "references <name>",
		Short: "Show the schemas a version refers to, and those that refer to it",
		Long: `Gives both directions for one version: the schemas its content uses, and the versions of other
schemas of the business unit that use it. Without --version, the last published version is read.

The platform does not know which projects hold a copy of the schema: they are not listed.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one line per reference; with -o json, uses and usedBy.`,
		Example: `  rmia schema references country
  rmia schema references country --version 1.0.0 -o json`,
	}
	cmd.Flags().StringVar(&version, "version", "", "version to read (default: the last published)")
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		v, err := chooseVersion(ctx, t, args[0], version, false)
		if err != nil {
			return nil, nil, err
		}
		uses, usedBy, err := bothReferences(ctx, t, args[0], v.Version)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"schema": args[0], "version": v.Version, "uses": uses, "usedBy": usedBy}, func(w io.Writer) {
			for _, r := range uses {
				fmt.Fprintf(w, "%s %s refers to %s %s, as %s\n", args[0], v.Version, r.Schema, r.Version, r.As)
			}
			for _, r := range usedBy {
				fmt.Fprintf(w, "%s %s refers to %s %s\n", r.Schema, r.Version, args[0], v.Version)
			}
			if len(uses)+len(usedBy) == 0 {
				fmt.Fprintf(w, "%s %s refers to no schema, and none refers to it\n", args[0], v.Version)
			}
		}, nil
	})
}

func newSchemaCheckCommand(d Deps) *cobra.Command {
	var schemaType string
	var from contentFlags
	cmd := &cobra.Command{
		Use:   "check <name>",
		Short: "Check a content before publishing it, without keeping it",
		Long: `Tells whether a content could be published as a version of the schema: its syntax, for its type,
then its compatibility with the versions already published, at the levels rmia schema rules show
gives. Each problem is given on its own. The schema may not exist yet: --type is then needed, and
only the syntax is checked.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   whether the content is accepted, then its problems; with -o json, valid, problems, the levels and the versions compared.
Next:     rmia schema publish <name> with the same file.`,
		Example: `  rmia schema check orders --file ./orders.yaml
  rmia schema check invoice --type AVRO --file ./invoice.avsc`,
	}
	from.bind(cmd)
	cmd.Flags().StringVar(&schemaType, "type", "", "type of a schema that does not exist yet: "+schemaTypesAre)
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		content, refs, err := from.read()
		if err != nil {
			return nil, nil, err
		}
		_, known, err := schemaToWrite(ctx, t, args[0], schemaType)
		if err != nil {
			return nil, nil, err
		}
		answer, err := checkContent(ctx, t, args[0], known, content, refs)
		if err != nil {
			return nil, nil, err
		}
		return answer, func(w io.Writer) {
			if answer.Valid {
				fmt.Fprintln(w, "Accepted: the content can be published")
			} else {
				fmt.Fprintln(w, "Refused:")
			}
			for _, p := range answer.Problems {
				fmt.Fprintln(w, "- "+p.line())
			}
			fmt.Fprintf(w, "Validity %s, compatibility %s", answer.Validity, answer.Compatibility)
			if len(answer.ComparedWith) > 0 {
				fmt.Fprintf(w, ", compared with %s", strings.Join(answer.ComparedWith, ", "))
			}
			fmt.Fprintln(w)
		}, nil
	})
}

// schemaToWrite gives the schema when it exists, and the type of what is written: its own, or
// the one given for a schema to create.
func schemaToWrite(ctx context.Context, t target, name, given string) (*schemaArtifact, string, error) {
	if err := checkSchemaName(name); err != nil {
		return nil, "", err
	}
	known := ""
	if given != "" {
		var err error
		if known, err = schemaTypeOf(given); err != nil {
			return nil, "", err
		}
	}
	existing, err := findSchema(ctx, t, name)
	switch {
	case err != nil:
		return nil, "", err
	case existing == nil && known == "":
		return nil, "", fmt.Errorf("no schema %s in the business unit: give --type for a new one, or see rmia schema list", name)
	case existing == nil:
		return nil, known, nil
	case known != "" && known != existing.Type:
		return nil, "", fmt.Errorf("the schema %s is of type %s, not %s", name, existing.Type, known)
	}
	return existing, existing.Type, nil
}
