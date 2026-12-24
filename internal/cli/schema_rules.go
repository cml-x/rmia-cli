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

// The checks the console offers, each with its levels from the loosest to the strictest.
var schemaRuleLevels = map[string][]string{
	"VALIDITY":      {"NONE", "SYNTAX_ONLY", "FULL"},
	"COMPATIBILITY": {"NONE", "BACKWARD", "BACKWARD_TRANSITIVE", "FORWARD", "FORWARD_TRANSITIVE", "FULL", "FULL_TRANSITIVE"},
}

// ruleLevel is a level and where it comes from: schema, business unit or none.
type ruleLevel struct {
	Level string `json:"level"`
	From  string `json:"from"`
}

type schemaRules struct {
	Schema        string    `json:"schema,omitempty"`
	Validity      ruleLevel `json:"validity"`
	Compatibility ruleLevel `json:"compatibility"`
}

func (r schemaRules) text(w io.Writer) {
	fmt.Fprintf(w, "Validity: %s (%s)\nCompatibility: %s (%s)\n", r.Validity.Level, r.Validity.From, r.Compatibility.Level, r.Compatibility.From)
}

func readRules(ctx context.Context, t target, name string) (schemaRules, error) {
	none := ruleLevel{"NONE", "none"}
	r := schemaRules{name, none, none}
	read := func(path, from string) error {
		var answer struct {
			Rules []struct {
				Type   string `json:"ruleType"`
				Config string `json:"config"`
			} `json:"rules"`
		}
		if err := t.call(ctx, http.MethodGet, path, nil, &answer); err != nil {
			return err
		}
		for _, rule := range answer.Rules {
			switch rule.Type {
			case "VALIDITY":
				r.Validity = ruleLevel{rule.Config, from}
			case "COMPATIBILITY":
				r.Compatibility = ruleLevel{rule.Config, from}
			}
		}
		return nil
	}
	if err := read(t.schemas("/schema-rules"), "business unit"); err != nil || name == "" {
		return r, err
	}
	return r, read(t.schemas("/schemas/%s/rules", name), "schema")
}

func newSchemaRulesCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rules",
		Short: "Show and set what is checked when a version is published",
		Long: `Two checks: the validity of the content, and its compatibility with the versions already published.
Each has a level, set for the business unit or for one schema, whose own level then replaces it.`,
		Example: `  rmia schema rules show orders
  rmia schema rules set orders --compatibility BACKWARD`,
	}
	cmd.AddCommand(newSchemaRulesShowCommand(d), newSchemaRulesSetCommand(d))
	return cmd
}

func firstArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func newSchemaRulesShowCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show [<name>]",
		Short: "Show the levels applied to a schema, or those of the business unit",
		Long: `Gives the level of validity and of compatibility applied when a version is published, and where each
comes from: the schema, the business unit, or none. Without a name, the levels of the business unit.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one line per check; with -o json, the levels and where they come from.`,
		Example: `  rmia schema rules show
  rmia schema rules show orders -o json`,
	}
	return inSchemas(d, cmd, cobra.MaximumNArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		if len(args) > 0 {
			if _, err := readSchema(ctx, t, args[0]); err != nil {
				return nil, nil, err
			}
		}
		r, err := readRules(ctx, t, firstArg(args))
		return r, r.text, err
	})
}

func newSchemaRulesSetCommand(d Deps) *cobra.Command {
	var validity, compatibility string
	cmd := &cobra.Command{
		Use:   "set [<name>]",
		Short: "Set the levels of a schema, or those of the business unit",
		Long: `Sets the level of a check for one schema or, without a name, for every schema of the business unit
that has no level of its own. default removes the level: a schema takes the one of the business unit
again. The versions already published are not checked again.

BACKWARD: whoever reads with the new version understands what was written with the previous one.
FORWARD: whoever reads with the previous one understands the new one. FULL: both. _TRANSITIVE
compares with every published version, where the others compare with the last.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the levels of the schema or of the business unit.
Prints:   the levels applied from now on.
Again:    safe.`,
		Example: `  rmia schema rules set orders --compatibility BACKWARD_TRANSITIVE
  rmia schema rules set --validity FULL
  rmia schema rules set orders --compatibility default`,
	}
	cmd.Flags().StringVar(&validity, "validity", "", "NONE, SYNTAX_ONLY, FULL or default")
	cmd.Flags().StringVar(&compatibility, "compatibility", "", "NONE, BACKWARD, BACKWARD_TRANSITIVE, FORWARD, FORWARD_TRANSITIVE, FULL, FULL_TRANSITIVE or default")
	return inSchemas(d, cmd, cobra.MaximumNArgs(1), func(ctx context.Context, t target, args []string) (any, func(io.Writer), error) {
		type change struct{ rule, level string }
		var changes []change
		for _, asked := range []struct{ rule, level string }{{"VALIDITY", validity}, {"COMPATIBILITY", compatibility}} {
			level := strings.ToUpper(strings.TrimSpace(asked.level))
			if level == "" {
				continue
			}
			if level != "DEFAULT" && !slices.Contains(schemaRuleLevels[asked.rule], level) {
				return nil, nil, fmt.Errorf("--%s is %s or default", strings.ToLower(asked.rule), strings.Join(schemaRuleLevels[asked.rule], ", "))
			}
			changes = append(changes, change{asked.rule, level})
		}
		if len(changes) == 0 {
			return nil, nil, errors.New("nothing to change: give --validity or --compatibility")
		}
		name, base := firstArg(args), t.schemas("/schema-rules")
		if name != "" {
			if _, err := readSchema(ctx, t, name); err != nil {
				return nil, nil, err
			}
			base = t.schemas("/schemas/%s/rules", name)
		}
		for _, c := range changes {
			var err error
			if c.level == "DEFAULT" {
				if err = t.call(ctx, http.MethodDelete, base+"/"+c.rule, nil, nil); isStatus(err, http.StatusNotFound) {
					err = nil
				}
			} else {
				err = t.call(ctx, http.MethodPut, base+"/"+c.rule, map[string]any{"config": c.level}, nil)
			}
			if err != nil {
				return nil, nil, err
			}
		}
		r, err := readRules(ctx, t, name)
		return r, r.text, err
	})
}
