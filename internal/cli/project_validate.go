package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/catalog"
	"github.com/cml-x/rmia-cli/internal/validate"
)

type validation struct {
	Project  string             `json:"project"`
	Ref      string             `json:"ref"`
	Valid    bool               `json:"valid"`
	Errors   int                `json:"errors"`
	Warnings int                `json:"warnings"`
	Problems []validate.Problem `json:"problems"`
	Notes    []string           `json:"notes,omitempty"`
}

func newProjectValidateCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var ref string
	source := catalogSource{runtime: "quarkus"}
	cmd := &cobra.Command{
		Use:   "validate <name>",
		Short: "Check a project before it is released or deployed, without deploying it",
		Long: `Checks the files of a project as they are on its default branch or at --ref, and lists what would
keep it from being built or started, with the file and the line:
  - the YAML, the JSON and the XML that cannot be read;
  - a component or a kamelet the catalog of Camel does not have;
  - a file a route names and the project lacks;
  - pom.xml missing, or lacking what the routes and .camel.json need;
  - the routes the project does not load;
  - a property a route reads and the project gives no value to;
  - a schema copied from the business unit and changed since, or with a newer version;
  - the operations of its OpenAPI contract that no route serves.

An error keeps the project from working; a warning is to be looked at. The components and the files
are looked for in the YAML routes only, and the options of the components are not checked.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   the problems, the errors first, then their number; with -o json, valid is false when there is an error.
Next:     rmia project write <name> to correct it, or rmia project release <name>.`,
		Example: `  rmia project validate orders
  rmia project validate orders --ref v1.2.0 -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			repo, at, err := branchOf(ctx, t, args[0], ref)
			if err != nil {
				return err
			}
			root, done, err := checkout(ctx, t, repo, args[0], at)
			defer done()
			if err != nil {
				return notAt(err, args[0], at)
			}
			v := validation{Project: args[0], Ref: at}
			known, err := knownComponents(ctx, d, source)
			if err != nil {
				v.Notes = append(v.Notes, "The components and the kamelets were not checked: "+err.Error())
			}
			report, err := validate.Project(root, known)
			if err != nil {
				return err
			}
			copies, notes := checkCopies(ctx, t, root, report)
			v.Notes = append(v.Notes, notes...)
			v.Problems = append(append([]validate.Problem{}, report.Problems...), copies...)
			for _, p := range v.Problems {
				if p.Severity == validate.Error {
					v.Errors++
				} else {
					v.Warnings++
				}
			}
			v.Valid = v.Errors == 0
			w := cmd.OutOrStdout()
			return out.print(w, v, func() {
				for _, p := range v.Problems {
					signal, where := "orange", p.File
					if p.Severity == validate.Error {
						signal = "red"
					}
					if p.Line > 0 {
						where += fmt.Sprintf(":%d", p.Line)
					}
					fmt.Fprintf(w, "%s  %s\n  %s\n", mark(w, signal, p.Severity), where, p.Message)
				}
				fmt.Fprintf(w, "%s at %s: %d errors, %d warnings\n", args[0], at, v.Errors, v.Warnings)
				printNotes(w, v.Notes)
			})
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "", "branch, tag or commit to check (default: the default branch)")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

// notAt explains the refusal of a ref the project does not have.
func notAt(err error, name, ref string) error {
	if isStatus(err, 404) {
		return fmt.Errorf("the project %s has no branch, tag or commit %s: rmia project releases and rmia project history give them", name, ref)
	}
	return err
}

func knownComponents(ctx context.Context, d Deps, source catalogSource) (validate.Known, error) {
	lc, err := source.load(ctx, d)
	if err != nil {
		return validate.Known{}, err
	}
	names := func(kind string) (map[string]bool, error) {
		entries, err := lc.entries(ctx, fileOf(kind))
		if err != nil {
			return nil, err
		}
		found := make(map[string]bool, len(entries))
		for name := range entries {
			found[name] = true
		}
		return found, nil
	}
	var known validate.Known
	var errs [2]error
	known.Components, errs[0] = names(catalog.Component)
	known.Kamelets, errs[1] = names(catalog.Kamelet)
	return known, errors.Join(errs[:]...)
}

// checkCopies compares the schemas copied into the project with what was published.
func checkCopies(ctx context.Context, t target, root string, report validate.Report) (problems []validate.Problem, notes []string) {
	add := func(severity, file, format string, args ...any) {
		problems = append(problems, validate.Problem{Severity: severity, File: file, Message: fmt.Sprintf(format, args...)})
	}
	links, err := readLinks(root)
	if err != nil {
		add(validate.Error, linksFile, "%v", err)
		return problems, nil
	}
	for _, link := range links.Schemas {
		file, err := projectPath(link.File)
		if err != nil {
			add(validate.Error, linksFile, "%v", err)
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			add(validate.Error, linksFile, "The copy of the schema %s, %s, is not in the project", link.Schema, link.File)
			continue
		}
		if fingerprint(content) != link.FileFingerprint {
			add(validate.Warning, link.File, "This copy of the schema %s %s was changed in the project: publish the change as a new version of the schema, or copy the published version again", link.Schema, link.Version)
		}
		if link.Type == "OPENAPI" && len(link.ReferencedBy) == 0 && !report.ContractFirst {
			problems = append(problems, checkContract(link.File, content, report)...)
		}
		if link.BusinessUnit != t.businessUnit || len(link.ReferencedBy) > 0 {
			continue
		}
		last, err := chooseVersion(ctx, t, link.Schema, "", true)
		switch {
		case err != nil:
			notes = append(notes, fmt.Sprintf("The versions of the schema %s could not be read: %v", link.Schema, err))
		case last.Version != link.Version:
			add(validate.Warning, link.File, "The schema %s has a newer version, %s, and the project holds %s: rmia project schema update takes it", link.Schema, last.Version, link.Version)
		}
	}
	return problems, notes
}

var pathParameter = regexp.MustCompile(`\{[^}/]*\}`)

// checkContract finds the operations of a contract that no route serves. A route may serve them
// under a path of its own, before the one of the contract.
func checkContract(file string, content []byte, report validate.Report) (problems []validate.Problem) {
	contract, err := readContract(content)
	if err != nil || (len(report.Serves) == 0 && report.OtherSources) {
		return nil
	}
	plain := func(p string) string { return path.Join("/", pathParameter.ReplaceAllString(p, "{}")) }
	for _, o := range contract.operations {
		served := slices.ContainsFunc(report.Serves, func(v validate.Verb) bool {
			return (v.Method == "" || v.Method == o.method) && strings.HasSuffix(plain(v.Path), plain(o.path))
		})
		if !served {
			problems = append(problems, validate.Problem{Severity: validate.Warning, File: file,
				Message: fmt.Sprintf("No route serves the operation %s of the contract, %s %s: rmia route from-schema writes one", o.id, strings.ToUpper(o.method), o.path)})
		}
	}
	return problems
}
