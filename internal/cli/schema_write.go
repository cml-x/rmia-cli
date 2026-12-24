package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// describeFlags are the title, the description and the labels of a schema.
type describeFlags struct {
	title, description string
	labels             []string
}

func (f *describeFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.title, "title", "", "title of the schema, shown in the lists")
	cmd.Flags().StringVar(&f.description, "description", "", "description of the schema")
	cmd.Flags().StringArrayVar(&f.labels, "label", nil, "label of the schema, as <key>=<value>; repeat it for several")
}

func (f *describeFlags) given() bool {
	return f.title != "" || f.description != "" || len(f.labels) > 0
}

type versionDone struct {
	Schema      string       `json:"schema"`
	Type        string       `json:"type"`
	Version     string       `json:"version"`
	State       string       `json:"state"`
	Fingerprint string       `json:"sha256,omitempty"`
	Check       *schemaCheck `json:"check,omitempty"`
}

func (v versionDone) text(w io.Writer) {
	state := map[string]string{stateDraft: "a draft", stateEnabled: "published", stateDeprecated: "deprecated", stateDisabled: "disabled"}[v.State]
	fmt.Fprintf(w, "%s %s, %s, is %s\n", v.Schema, v.Version, v.Type, state)
}

// newVersion is a content to send as a version of a schema; about describes a schema to create.
type newVersion struct {
	schema, schemaType, version, changes, content string
	refs                                          []schemaReference
	draft                                         bool
	about                                         *describeFlags
}

func (n newVersion) send(ctx context.Context, t target) (versionDone, error) {
	first := map[string]any{
		"version": n.version, "isDraft": n.draft,
		"content": map[string]any{
			"content": n.content, "contentType": contentTypeOf(n.schemaType, n.content), "references": t.registryReferences(n.refs),
		},
	}
	if n.changes != "" {
		first["description"] = n.changes
	}
	body := map[string]any{"artifactId": n.schema, "artifactType": n.schemaType, "firstVersion": first}
	if n.about != nil {
		labels, err := labelsOf(n.about.labels)
		if err != nil {
			return versionDone{}, err
		}
		// The search reads the title: a schema without one would not be found.
		body["name"] = orElseText(n.about.title, n.schema)
		body["description"], body["labels"] = n.about.description, labels
	}
	if err := t.call(ctx, http.MethodPost, t.schemas("/schemas"), body, nil); err != nil {
		return versionDone{}, err
	}
	state := stateEnabled
	if n.draft {
		state = stateDraft
	}
	return versionDone{Schema: n.schema, Type: n.schemaType, Version: n.version, State: state, Fingerprint: fingerprint([]byte(n.content))}, nil
}

func newSchemaPublishCommand(d Deps) *cobra.Command {
	var schemaType, version, changes string
	var from contentFlags
	var about describeFlags
	cmd := &cobra.Command{
		Use:   "publish <name>",
		Short: "Check a content, then publish it as a new version of a schema",
		Long: `Checks the content as rmia schema check does, then publishes it in one call: as the next version of
the schema or, when it does not exist, as the first one of a new schema, which needs --type.
Nothing is written when the check refuses the content.

The content of a published version never changes again. To have it reviewed first, make a draft
with rmia schema create or rmia schema version create.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the schema, when it is new, and its version.
Prints:   the version published; with -o json, also its fingerprint and the check.
Again:    publishes one more version, even with the same content.
Next:     rmia route from-schema <project> <schema>, for an OpenAPI contract.`,
		Example: `  rmia schema publish orders --type OPENAPI --file ./orders.yaml --title "Orders API"
  rmia schema publish orders --file ./orders.yaml --version 2.0.0 --changes "Adds the refunds"`,
	}
	from.bind(cmd)
	cmd.Flags().StringVar(&schemaType, "type", "", "type of a new schema: "+schemaTypesAre)
	cmd.Flags().StringVar(&version, "version", "", "number of the version (default: the last one plus one, 1.0.0 for a new schema)")
	cmd.Flags().StringVar(&changes, "changes", "", "what this version changes")
	about.bind(cmd)
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		name := args[0]
		content, refs, err := from.read()
		if err != nil {
			return nil, nil, err
		}
		existing, known, err := schemaToWrite(ctx, t, name, schemaType)
		if err != nil {
			return nil, nil, err
		}
		n := newVersion{schema: name, schemaType: known, version: orElseText(version, firstVersion), changes: changes, content: content, refs: refs, about: &about}
		if existing != nil {
			if about.given() {
				return nil, nil, fmt.Errorf("the schema %s exists: its title, its description and its labels change with rmia schema metadata set %s", name, name)
			}
			if n.version, err = newVersionOf(ctx, t, name, version); err != nil {
				return nil, nil, err
			}
			n.about = nil
		}
		check, err := checkContent(ctx, t, name, known, content, refs)
		if err != nil {
			return nil, nil, err
		}
		if err := check.refusal(); err != nil {
			return nil, nil, err
		}
		done, err := n.send(ctx, t)
		done.Check = &check
		return done, done.text, err
	})
}

func newSchemaCreateCommand(d Deps) *cobra.Command {
	var schemaType, version string
	var from contentFlags
	var about describeFlags
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a schema with a first version that stays a draft",
		Long: `Creates a schema whose first version is a draft: its content can still change and no project copies
it. rmia schema publish creates and publishes in one step.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the schema and its draft.
Prints:   the draft created.
Again:    refused: the name is taken.
Next:     rmia schema version publish <name> <version>.`,
		Example: `  rmia schema create orders --type OPENAPI --file ./orders.yaml --title "Orders API" --label domain=sales`,
	}
	from.bind(cmd)
	cmd.Flags().StringVar(&schemaType, "type", "", "type of the schema: "+schemaTypesAre)
	requireFlags(cmd, "type")
	cmd.Flags().StringVar(&version, "version", firstVersion, "number of the first version")
	about.bind(cmd)
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		content, refs, err := from.read()
		if err != nil {
			return nil, nil, err
		}
		existing, known, err := schemaToWrite(ctx, t, args[0], schemaType)
		if err != nil {
			return nil, nil, err
		}
		if existing != nil {
			return nil, nil, fmt.Errorf("the schema %s exists: add a draft to it with rmia schema version create %s", args[0], args[0])
		}
		done, err := newVersion{schema: args[0], schemaType: known, version: version, content: content, refs: refs, draft: true, about: &about}.send(ctx, t)
		return done, done.text, err
	})
}

func newSchemaVersionCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Add a version to a schema, publish it and change its state",
		Long: `A version is a draft until it is published. A published version keeps its content; it can only be
deprecated or disabled, then enabled again.`,
		Example: `  rmia schema version create orders --file ./orders.yaml
  rmia schema version publish orders 1.1.0
  rmia schema version state orders 1.0.0 deprecated`,
	}
	cmd.AddCommand(newSchemaVersionCreateCommand(d), newSchemaVersionPublishCommand(d), newSchemaVersionStateCommand(d))
	return cmd
}

func newSchemaVersionCreateCommand(d Deps) *cobra.Command {
	var version, changes string
	var from contentFlags
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Add a draft version to a schema",
		Long: `Adds a version to a schema that exists. It is a draft: its content can still change, and no project
copies it before it is published.

Needs:    rmia login; rmia set-bu or --business-unit; the schema, from rmia schema create or rmia schema publish.
Writes:   the draft.
Prints:   the draft created.
Again:    adds one more draft.
Next:     rmia schema version publish <name> <version>.`,
		Example: `  rmia schema version create orders --file ./orders.yaml
  rmia schema version create orders --file ./orders.yaml --version 2.0.0 --changes "Adds the refunds"`,
	}
	from.bind(cmd)
	cmd.Flags().StringVar(&version, "version", "", "number of the version (default: the last one plus one)")
	cmd.Flags().StringVar(&changes, "changes", "", "what this version changes")
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		content, refs, err := from.read()
		if err != nil {
			return nil, nil, err
		}
		a, err := readSchema(ctx, t, args[0])
		if err != nil {
			return nil, nil, err
		}
		number, err := newVersionOf(ctx, t, args[0], version)
		if err != nil {
			return nil, nil, err
		}
		done, err := newVersion{schema: args[0], schemaType: a.Type, version: number, changes: changes, content: content, refs: refs, draft: true}.send(ctx, t)
		return done, done.text, err
	})
}

func setState(ctx context.Context, t target, name, version, state string) error {
	return t.call(ctx, http.MethodPut, t.schemas("/schemas/%s/versions/%s/state", name, version), map[string]any{"state": state}, nil)
}

func schemaAndVersion(ctx context.Context, t target, name, version string) (schemaArtifact, schemaVersion, error) {
	a, err := readSchema(ctx, t, name)
	if err != nil {
		return a, schemaVersion{}, err
	}
	v, err := readVersion(ctx, t, name, version)
	return a, v, err
}

func newSchemaVersionPublishCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "publish <name> <version>",
		Short: "Check a draft, then publish it",
		Long: `Checks the content of the draft as rmia schema check does, then publishes it: its content no longer
changes and projects can copy it. The draft stays as it is when the check refuses it.

Needs:    rmia login; rmia set-bu or --business-unit; a draft, from rmia schema versions <name>.
Writes:   the state of the version.
Prints:   the version published.
Again:    refused: the version is no longer a draft.
Next:     rmia route from-schema <project> <schema>, for an OpenAPI contract.`,
		Example: `  rmia schema version publish orders 1.1.0`,
	}
	return inSchemas(d, cmd, cobra.ExactArgs(2), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		name, version := args[0], args[1]
		a, v, err := schemaAndVersion(ctx, t, name, version)
		if err != nil {
			return nil, nil, err
		}
		if v.State != stateDraft {
			return nil, nil, fmt.Errorf("%s %s is no longer a draft (%s)", name, version, strings.ToLower(v.State))
		}
		content, err := readContent(ctx, t, name, version)
		if err != nil {
			return nil, nil, err
		}
		refs, err := readReferences(ctx, t, name, version, "outbound")
		if err != nil {
			return nil, nil, err
		}
		check, err := checkContent(ctx, t, name, a.Type, content, refs)
		if err != nil {
			return nil, nil, err
		}
		if err := check.refusal(); err != nil {
			return nil, nil, err
		}
		if err := setState(ctx, t, name, version, stateEnabled); err != nil {
			return nil, nil, err
		}
		done := versionDone{name, a.Type, version, stateEnabled, fingerprint([]byte(content)), &check}
		return done, done.text, nil
	})
}

func newSchemaVersionStateCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "state <name> <version> <state>",
		Short: "Deprecate, disable or enable again a published version",
		Long: `Changes the state of a published version: deprecated (still readable, no longer advised), disabled
(its content is no longer given) or enabled. A version other schemas refer to is not disabled. A
draft is published with rmia schema version publish.

The projects that hold a copy of the version keep it. The platform does not know which ones do:
ask the user before a version is disabled.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the state of the version.
Prints:   the version and its state.
Again:    safe.`,
		Example: `  rmia schema version state orders 1.0.0 deprecated
  rmia schema version state orders 1.0.0 enabled`,
	}
	return inSchemas(d, cmd, cobra.ExactArgs(3), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		name, version, state := args[0], args[1], strings.ToUpper(args[2])
		if !contains([]string{stateEnabled, stateDeprecated, stateDisabled}, state) {
			return nil, nil, errors.New("the state is deprecated, disabled or enabled")
		}
		a, v, err := schemaAndVersion(ctx, t, name, version)
		if err != nil {
			return nil, nil, err
		}
		if v.State == stateDraft {
			return nil, nil, fmt.Errorf("%s %s is a draft: publish it with rmia schema version publish %s %s, or delete it with rmia schema delete %s --version %s", name, version, name, version, name, version)
		}
		if state == stateDisabled && v.State != stateDisabled {
			users, err := usersOf(ctx, t, name, []schemaVersion{v})
			if err != nil {
				return nil, nil, err
			}
			if len(users) > 0 {
				return nil, nil, fmt.Errorf("%s %s is not disabled, other schemas refer to it: %s. Deprecate it instead", name, version, namesOf(users))
			}
		}
		if v.State != state {
			if err := setState(ctx, t, name, version, state); err != nil {
				return nil, nil, err
			}
		}
		done := versionDone{Schema: name, Type: a.Type, Version: version, State: state}
		return done, done.text, nil
	})
}

func newSchemaDraftCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "draft",
		Short:   "Change the content of a draft",
		Long:    `A draft is a version not published yet: it is the only one whose content can change.`,
		Example: `  rmia schema draft update orders 1.1.0 --file ./orders.yaml`,
	}
	cmd.AddCommand(newSchemaDraftUpdateCommand(d))
	return cmd
}

func newSchemaDraftUpdateCommand(d Deps) *cobra.Command {
	var file, basedOn string
	cmd := &cobra.Command{
		Use:   "update <name> <version>",
		Short: "Replace the content of a draft",
		Long: `Replaces the whole content of a draft. A published version is refused: add another one with
rmia schema version create. With --based-on, the change is also refused when someone saved another
content since it was read. The schemas the draft refers to stay the same.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the content of the draft.
Prints:   the draft and its new fingerprint.
Again:    safe without --based-on; with it, refused, the content having changed.
Next:     rmia schema version publish <name> <version>.`,
		Example: `  rmia schema draft update orders 1.1.0 --file ./orders.yaml`,
	}
	cmd.Flags().StringVar(&file, "file", "", "file that holds the whole new content")
	requireFlags(cmd, "file")
	cmd.Flags().StringVar(&basedOn, "based-on", "", "sha256 of the content that was read, as rmia schema show gives it")
	return inSchemas(d, cmd, cobra.ExactArgs(2), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		name, version := args[0], args[1]
		content, _, err := (&contentFlags{file: file}).read()
		if err != nil {
			return nil, nil, err
		}
		a, v, err := schemaAndVersion(ctx, t, name, version)
		if err != nil {
			return nil, nil, err
		}
		if v.State != stateDraft {
			return nil, nil, fmt.Errorf("%s %s is published: its content no longer changes. Add a draft with rmia schema version create %s", name, version, name)
		}
		body := map[string]any{"content": content, "contentType": contentTypeOf(a.Type, content)}
		if basedOn != "" {
			now, err := readContent(ctx, t, name, version)
			if err != nil {
				return nil, nil, err
			}
			if fingerprint([]byte(now)) != basedOn {
				return nil, nil, fmt.Errorf("the content of %s %s changed since it was read: read it again with rmia schema show %s --version %s, then carry your changes over", name, version, name, version)
			}
			body["basedOn"] = v.ContentID
		}
		if err := t.call(ctx, http.MethodPut, t.schemas("/schemas/%s/versions/%s/content", name, version), body, nil); err != nil {
			return nil, nil, err
		}
		done := versionDone{Schema: name, Type: a.Type, Version: version, State: stateDraft, Fingerprint: fingerprint([]byte(content))}
		return done, done.text, nil
	})
}

func newSchemaMetadataCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "metadata",
		Short:   "Change the title, the description and the labels of a schema",
		Long:    `What describes a schema can change at any time: its versions and their contents stay as they are.`,
		Example: `  rmia schema metadata set orders --title "Orders API" --label domain=sales`,
	}
	cmd.AddCommand(newSchemaMetadataSetCommand(d))
	return cmd
}

func newSchemaMetadataSetCommand(d Deps) *cobra.Command {
	var about describeFlags
	var removed []string
	cmd := &cobra.Command{
		Use:   "set <name>",
		Short: "Set the title, the description and the labels of a schema",
		Long: `Changes what is given and leaves the rest: a label given is added or replaced, the others stay.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the title, the description and the labels of the schema.
Prints:   that the schema is changed; with -o json, the schema as it is now.
Again:    safe.`,
		Example: `  rmia schema metadata set orders --description "Orders of the web shop"
  rmia schema metadata set orders --label domain=sales --remove-label draft-owner`,
	}
	about.bind(cmd)
	cmd.Flags().StringArrayVar(&removed, "remove-label", nil, "key of a label to remove; repeat it for several")
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		given, err := labelsOf(about.labels)
		if err != nil {
			return nil, nil, err
		}
		title, description := cmd.Flags().Changed("title"), cmd.Flags().Changed("description")
		if !title && !description && len(given)+len(removed) == 0 {
			return nil, nil, errors.New("nothing to change: give --title, --description, --label or --remove-label")
		}
		a, err := readSchema(ctx, t, args[0])
		if err != nil {
			return nil, nil, err
		}
		if title {
			a.Name = about.title
		}
		if description {
			a.Description = about.description
		}
		labels := map[string]string{}
		for key, value := range a.Labels {
			if !slices.Contains(removed, key) {
				labels[key] = value
			}
		}
		for key, value := range given {
			labels[key] = value
		}
		a.Labels = labels
		body := map[string]any{"name": a.Name, "description": a.Description, "labels": labels}
		if err := t.call(ctx, http.MethodPut, t.schemas("/schemas/%s", args[0]), body, nil); err != nil {
			return nil, nil, err
		}
		view := a.view()
		view.ModifiedOn = ""
		return view, func(w io.Writer) { fmt.Fprintf(w, "%s changed\n", args[0]) }, nil
	})
}

func newSchemaDeleteCommand(d Deps) *cobra.Command {
	var version string
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a draft, or a schema that no other schema refers to",
		Long: `Deletes the schema with all its versions or, with --version, one draft. A published version is not
deleted on its own: deprecate or disable it. A schema others refer to is not deleted. --yes stands
for the confirmation of the console.

The projects that hold a copy of the schema keep it. The platform does not know which ones do:
check with the user that none still follows it.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   removes the schema or the draft, for good.
Prints:   what is deleted.
Again:    refused: it no longer exists.`,
		Example: `  rmia schema delete orders --version 1.1.0 --yes
  rmia schema delete old-orders --yes`,
	}
	cmd.Flags().StringVar(&version, "version", "", "draft to delete (default: the whole schema)")
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm that it is lost for good")
	return inSchemas(d, cmd, cobra.ExactArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		name := args[0]
		if _, err := readSchema(ctx, t, name); err != nil {
			return nil, nil, err
		}
		what, path := "the schema "+name, t.schemas("/schemas/%s", name)
		answer := map[string]any{"schema": name, "deleted": true}
		var versions []schemaVersion
		if version != "" {
			v, err := readVersion(ctx, t, name, version)
			if err != nil {
				return nil, nil, err
			}
			if v.State != stateDraft {
				return nil, nil, fmt.Errorf("%s %s is published and is not deleted: deprecate or disable it with rmia schema version state %s %s deprecated", name, version, name, version)
			}
			what, path = "the draft "+name+" "+version, t.schemas("/schemas/%s/versions/%s", name, version)
			answer["version"] = version
			versions = []schemaVersion{v}
		} else {
			var err error
			if versions, err = allVersions(ctx, t, name); err != nil {
				return nil, nil, err
			}
		}
		users, err := usersOf(ctx, t, name, versions)
		if err != nil {
			return nil, nil, err
		}
		if len(users) > 0 {
			return nil, nil, fmt.Errorf("%s is not deleted, other schemas refer to it: %s", what, namesOf(users))
		}
		if !yes {
			return nil, nil, notConfirmed(what)
		}
		if err := t.call(ctx, http.MethodDelete, path, nil, nil); err != nil {
			return nil, nil, err
		}
		return answer, func(w io.Writer) { fmt.Fprintf(w, "Deleted %s\n", what) }, nil
	})
}
