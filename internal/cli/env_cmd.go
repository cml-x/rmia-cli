package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/config"
)

func newSetEnvCommand(d Deps) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:     "set-env [<environment>]",
		Aliases: []string{"switch-env"},
		Short:   "Choose the environment the next commands act in, by its name or its alias, or in a list",
		Long: `Records the environment in ~/.rmia/config.json. The commands that act in an environment
(env status, service, link, policy, log) then use it unless --env says otherwise. The
environment must be one of the business unit of rmia set-bu, as the console lists them.
Without a name, a list shows them (alias, name, type) to choose from with the arrows.

Needs:    rmia login; rmia set-bu; a terminal to choose from the list.
Writes:   environment in ~/.rmia/config.json.
Prints:   the environment chosen; an unknown one lists those that exist.
Again:    safe; the last one chosen holds. Changing business unit drops it.`,
		Example: `  rmia set-env production
  rmia set-env n4k2m9x7q1w8e5r3t6y0
  rmia switch-env`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			var env environment
			if len(args) == 1 {
				if env, err = findEnvironment(cmd.Context(), t, args[0]); err != nil {
					return err
				}
			} else {
				envs, err := listEnvironments(cmd.Context(), t)
				if err != nil {
					return err
				}
				switch {
				case len(envs) == 0:
					return errors.New("the business unit has no environment yet: create one with rmia env create --alias <alias> --target <target> --use")
				case d.Prompt == nil:
					return fmt.Errorf("give the environment: rmia set-env <alias or name>\n%s", strings.Join(envLabels(envs), "\n"))
				}
				current := 0
				if c, err := d.Context.Load(); err == nil && c.Environment != nil {
					for i, e := range envs {
						if e.Name == c.Environment.ID {
							current = i
						}
					}
				}
				i, err := d.Prompt.Choose("Environment", envLabels(envs), current)
				if err != nil {
					return err
				}
				env = envs[i]
			}
			if _, err := updateContext(cmd.Context(), d, func(c *config.Context) { c.Environment = namedEnv(env) }); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Environment %s\n", environmentShown(namedEnv(env)))
			return nil
		},
	}
	s.bindBusinessUnit(cmd)
	return cmd
}

func newEnvCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "env",
		Short: "List, create, follow and delete the environments of a business unit",
		Long: `An environment is where integrations run: it is placed on one target (a namespace of a
cluster) and holds services (rmia service), private links (rmia link) and network policies
(rmia policy). These commands do what the Environments page of the console does.`,
		Example: `  rmia env list
  rmia env create --alias production --target paris-prod --type production
  rmia env status
  rmia env events --warnings
  rmia env delete production --yes`,
	}
	cmd.AddCommand(newEnvListCommand(d), newEnvCreateCommand(d), newEnvStatusCommand(d), newEnvEventsCommand(d), newEnvUsageCommand(d), newEnvDeleteCommand(d))
	return cmd
}

func newEnvListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the environments of the business unit",
		Long: `Lists the environments of the business unit as the console does: those the platform made for
itself are left out. The environment of rmia set-env is marked with *.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   name, alias, type and targets of each environment; with -o json, the list of the platform.`,
		Example: `  rmia env list
  rmia env list -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			envs, err := listEnvironments(cmd.Context(), t)
			if err != nil {
				return err
			}
			chosen := ""
			if c, err := d.Context.Load(); err == nil && c.Environment != nil {
				chosen = c.Environment.ID
			}
			w := cmd.OutOrStdout()
			return out.print(w, envs, func() {
				if len(envs) == 0 {
					fmt.Fprintln(w, "No environment yet. Create one with: rmia env create --alias <alias> --target <target>")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "\tNAME\tALIAS\tTYPE\tTARGETS")
				for _, env := range envs {
					current := ""
					if env.Name == chosen {
						current = "*"
					}
					targets := make([]string, len(env.Targets))
					for i, target := range env.Targets {
						targets[i] = config.FirstOf(target.Alias, target.Name)
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", current, env.Name, orDash(env.Alias), typeLabel(env.Type), orDash(strings.Join(targets, ", ")))
				}
				tw.Flush()
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

var environmentTypes = []string{"sandbox", "development", "production"}

// environmentRequest is what the dialog of the console sends to create an environment.
type environmentRequest struct {
	alias, kind, target, description string
	allowConflict                    bool
}

// createEnvironment creates an environment as the dialog of the console does: the alias in
// lowercase, the configurations of the business unit made available in it.
func createEnvironment(ctx context.Context, t target, r environmentRequest) (environment, error) {
	body := map[string]any{
		"alias":               strings.ToLower(strings.TrimSpace(r.alias)),
		"type":                r.kind,
		"targets":             []string{r.target},
		"project":             t.businessUnit,
		"allowTargetConflict": r.allowConflict,
	}
	if r.description != "" {
		body["description"] = r.description
	}
	var created environment
	err := t.call(ctx, http.MethodPost, "/cloud/v1/environments", body, &created)
	return created, err
}

func newEnvCreateCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var alias, description, kind, targetName string
	var allowConflict, use bool
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an environment on a target",
		Long: `Creates an environment on one target, as the dialog of the console does: the alias is written
in lowercase (it names the log stream of the environment) and the platform gives the
environment its name. The configurations of the business unit are made available in it.

Needs:    rmia login; rmia set-bu or --business-unit; a target (rmia target list, rmia target
          create).
Writes:   the environment in the platform.
Prints:   the name the platform gave the environment; with --use, it becomes the one of set-env.
Again:    creates another environment: an alias is not unique.
Next:     rmia set-env <name>, then rmia service activate <service>.`,
		Example: `  rmia env create --alias production --target paris-prod --type production --use
  rmia env create --alias sandbox-2 --target paris-dev --allow-target-conflict`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(alias) == "" {
				return errors.New("alias is required")
			}
			if !contains(environmentTypes, kind) {
				return fmt.Errorf("--type is one of %s", strings.Join(environmentTypes, ", "))
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			chosen, err := findTarget(cmd.Context(), t, targetName)
			if err != nil {
				return err
			}
			created, err := createEnvironment(cmd.Context(), t, environmentRequest{
				alias: alias, kind: kind, target: chosen.Name, description: description, allowConflict: allowConflict,
			})
			if err != nil {
				return err
			}
			if use {
				if _, err := updateContext(cmd.Context(), d, func(c *config.Context) {
					c.Environment = &config.Named{ID: created.Name, Name: created.Alias}
				}); err != nil {
					return err
				}
			}
			w := cmd.OutOrStdout()
			return out.print(w, created, func() {
				fmt.Fprintf(w, "Environment %s created on %s, as %s\n", environmentShown(&config.Named{ID: created.Name, Name: created.Alias}), config.FirstOf(chosen.Alias, chosen.Name), created.Name)
				if use {
					fmt.Fprintln(w, "The next commands act in it.")
				} else {
					fmt.Fprintf(w, "Act in it with: rmia set-env %s\n", created.Name)
				}
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&alias, "alias", "", "name shown in the console, written in lowercase")
	fl.StringVar(&targetName, "target", "", "target the environment is placed on, by its name or its alias")
	fl.StringVar(&kind, "type", "sandbox", "sandbox, development or production")
	fl.StringVar(&description, "description", "", "what the environment is for")
	fl.BoolVar(&allowConflict, "allow-target-conflict", false, "allow several environments on the same target")
	fl.BoolVar(&use, "use", false, "make it the environment of rmia set-env")
	requireFlags(cmd, "alias", "target")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

// envParts is what an environment holds, read as its page in the console reads it.
type envParts struct {
	Services servicesAnswer `json:"services"`
	Links    []linkSummary  `json:"links"`
	Policies []policyEntry  `json:"policies"`
}

func readEnvParts(ctx context.Context, t target) (envParts, error) {
	var parts envParts
	if err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/services", t.env), nil, &parts.Services); err != nil {
		return parts, err
	}
	var links struct {
		Links []linkSummary `json:"links"`
	}
	if err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/links", t.env), nil, &links); err != nil {
		return parts, err
	}
	var policies struct {
		Policies []policyEntry `json:"policies"`
	}
	if err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/policies", t.env), nil, &policies); err != nil {
		return parts, err
	}
	parts.Links, parts.Policies = links.Links, policies.Policies
	return parts, nil
}

// navLabels are the names of the services in the menu of the console.
var navLabels = map[string]string{
	"integration-engine": "Integration Engine",
	"event-streams":      "Event Streams",
	"logging":            "Logging",
	"secret-service":     "Secrets",
}

// stillConfigured is what keeps an environment from being deleted, named as the console names it.
func stillConfigured(parts envParts) []string {
	var left []string
	for _, service := range parts.Services.Services {
		if service.Configured {
			left = append(left, config.FirstOf(navLabels[service.Service], service.Name))
		}
	}
	for _, link := range parts.Links {
		left = append(left, "the link "+link.Name)
	}
	for _, policy := range parts.Policies {
		left = append(left, "the policy "+policy.Name)
	}
	return left
}

func newEnvStatusCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show where an environment and each of its parts stand, as its page in the console",
		Long: `Shows the state of the environment as a whole, then of each service, private link and network
policy, with the colors and labels of the console: green Ready or Connected, orange Not ready or
Waiting for the remote side, red Failed, gray when not activated or moving. The reason is
given when something is not ready.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per part; with -o json, what the platform answered.`,
		Example: `  rmia env status
  rmia env status --env production -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			parts, err := readEnvParts(cmd.Context(), t)
			if err != nil {
				return err
			}
			linkStates := make([]linkStatus, len(parts.Links))
			for i, link := range parts.Links {
				if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/links/%s/status", t.env, link.Name), nil, &linkStates[i]); err != nil {
					return err
				}
			}
			policyStates := make([]policyStatus, len(parts.Policies))
			for i, policy := range parts.Policies {
				if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/policies/%s/status", t.env, policy.Name), nil, &policyStates[i]); err != nil {
					return err
				}
			}
			w := cmd.OutOrStdout()
			answer := map[string]any{"environment": parts.Services, "links": linkStates, "policies": policyStates}
			return out.print(w, answer, func() {
				fmt.Fprintf(w, "Environment %s   %s\n", t.env, mark(w, parts.Services.Signal, parts.Services.Label))
				if parts.Services.Reason != "" {
					fmt.Fprintf(w, "  %s\n", parts.Services.Reason)
				}
				fmt.Fprintln(w)
				tw := table(w)
				fmt.Fprintln(tw, "PART\tSTATE\tAPPLICATION\tREASON")
				for _, service := range parts.Services.Services {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", service.Name, mark(w, service.Signal, service.Label), orDash(service.Application), orDash(service.Reason))
				}
				for _, link := range linkStates {
					fmt.Fprintf(tw, "Link %s\t%s\t%s\t%s\n", link.Name, mark(w, toneSignal(link.Tone), link.Label), link.Application, orDash(link.Error))
				}
				for _, policy := range policyStates {
					fmt.Fprintf(tw, "Policy %s\t%s\t%s\t%s\n", policy.Name, mark(w, policy.Signal, policy.Label), policy.Application, orDash(policy.Reason))
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newEnvDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <environment>",
		Short: "Delete an environment once nothing is left in it",
		Long: `Deletes an environment, by its name or its alias. As in the console, an environment is deleted
once none of its services, private links and network policies is left: delete each first
(rmia service delete, rmia link delete, rmia policy delete).
--yes stands for the confirmation.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   removes the environment from the platform.
Prints:   what is still in the environment, or that it is deleted.
Again:    an environment already deleted is not found.`,
		Example: `  rmia env delete production --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the environment " + args[0])
			}
			s.env = args[0]
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			parts, err := readEnvParts(cmd.Context(), t)
			if err != nil {
				return err
			}
			if left := stillConfigured(parts); len(left) > 0 {
				return fmt.Errorf("delete first: %s. An environment is deleted once none of its services is left", strings.Join(left, ", "))
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/environments/%s", t.env), nil, nil); err != nil {
				return err
			}
			_, _ = updateContext(cmd.Context(), d, func(c *config.Context) {
				if c.Environment != nil && c.Environment.ID == t.env {
					c.Environment = nil
				}
			})
			fmt.Fprintf(cmd.OutOrStdout(), "Environment %s deleted\n", t.env)
			return nil
		},
	}
	s.bindBusinessUnit(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(cmd, "yes")
	return cmd
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
