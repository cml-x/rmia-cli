package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// excludedTemplates are the templates of the platform's own machinery, which the console does
// not offer.
var excludedTemplates = map[string]bool{"nacos-server": true, "nacos-config": true, "helm-repository": true, "dex-connector": true}

type configTemplate struct {
	Name        string `json:"name"`
	Alias       string `json:"alias"`
	Namespace   string `json:"namespace"`
	Description string `json:"description"`
	Sensitive   bool   `json:"sensitive"`
	UISchema    []struct {
		JSONKey     string `json:"jsonKey"`
		Label       string `json:"label"`
		Description string `json:"description"`
		UIType      string `json:"uiType"`
		Validate    *struct {
			Required bool `json:"required"`
		} `json:"validate"`
	} `json:"uiSchema"`
}

type storedConfig struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Alias       string `json:"alias,omitempty"`
	Description string `json:"description,omitempty"`
	Sensitive   bool   `json:"sensitive"`
	// Shared marks one of the platform, open to every business unit: it is only read and distributed.
	Shared   bool `json:"shared,omitempty"`
	Template struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"template"`
	CreatedTime string          `json:"createdTime,omitempty"`
	Properties  json.RawMessage `json:"properties,omitempty"`
}

type distribution struct {
	Name    string `json:"name"`
	Configs []struct {
		Name string `json:"name"`
	} `json:"configs"`
	Targets []struct {
		ClusterName string `json:"clusterName"`
		Namespace   string `json:"namespace"`
	} `json:"targets"`
	Status *struct {
		Status string `json:"status"`
	} `json:"status"`
}

// distributionReading is the state of a distribution as the console colors it.
func distributionReading(d distribution) (label, signal string) {
	if d.Status == nil || d.Status.Status == "" {
		return "pending", "gray"
	}
	switch strings.ToLower(d.Status.Status) {
	case "running", "succeeded":
		return d.Status.Status, "green"
	case "failed", "workflowfailed":
		return d.Status.Status, "red"
	}
	return d.Status.Status, "gray"
}

func listTemplates(ctx context.Context, t target) ([]configTemplate, error) {
	var answer struct {
		Templates []configTemplate `json:"templates"`
	}
	if err := t.call(ctx, http.MethodGet, "/secret/v1/config_templates", nil, &answer); err != nil {
		return nil, err
	}
	shown := answer.Templates[:0]
	for _, template := range answer.Templates {
		if !excludedTemplates[template.Name] {
			shown = append(shown, template)
		}
	}
	return shown, nil
}

func readTemplate(ctx context.Context, t target, name string) (configTemplate, error) {
	var template configTemplate
	err := t.call(ctx, http.MethodGet, t.path("/secret/v1/config_templates/%s", name), nil, &template)
	return template, err
}

// listConfigs reads the list of each template, merged by name, as the console does: never the
// search, whose index can miss configurations.
func listConfigs(ctx context.Context, t target, only string) ([]storedConfig, error) {
	names := []string{only}
	if only == "" {
		templates, err := listTemplates(ctx, t)
		if err != nil {
			return nil, err
		}
		names = names[:0]
		for _, template := range templates {
			names = append(names, template.Name)
		}
	}
	seen := map[string]bool{}
	var configs []storedConfig
	refused := 0
	for _, name := range names {
		var answer struct {
			Configs []storedConfig `json:"configs"`
		}
		err := t.call(ctx, http.MethodGet, "/secret/v1/project/configs?template="+url.QueryEscape(name), nil, &answer)
		var apiErr interface{ Error() string }
		if err != nil && errors.As(err, &apiErr) && strings.Contains(err.Error(), "refused") {
			refused++
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, config := range answer.Configs {
			if !seen[config.Name] {
				seen[config.Name] = true
				configs = append(configs, config)
			}
		}
	}
	if refused > 0 && refused == len(names) {
		return nil, errors.New("the platform refused to list the configurations: you lack the permission")
	}
	sort.Slice(configs, func(i, j int) bool { return configs[i].Name < configs[j].Name })
	return configs, nil
}

func readConfig(ctx context.Context, t target, name string) (storedConfig, error) {
	var config storedConfig
	err := t.call(ctx, http.MethodGet, t.path("/secret/v1/project/configs/%s", name), nil, &config)
	return config, err
}

// contentOf reads what a configuration holds, a sensitive one included.
func contentOf(ctx context.Context, t target, name string) (map[string]any, error) {
	var config storedConfig
	if err := t.call(ctx, http.MethodGet, t.path("/secret/v1/project/configs/%s/content", name), nil, &config); err != nil {
		return nil, err
	}
	return propertiesOf(config.Properties)
}

// propertiesOf reads properties sent as a JSON object or as a JSON document in a string.
func propertiesOf(raw json.RawMessage) (map[string]any, error) {
	properties := map[string]any{}
	if len(raw) == 0 || string(raw) == "null" {
		return properties, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	if err := json.Unmarshal(raw, &properties); err != nil {
		return nil, fmt.Errorf("the content of the configuration cannot be read: %w", err)
	}
	return properties, nil
}

// secretValues reads the values of a configuration: a JSON file, or JSON on the standard input.
// They never come from the command line, where they would stay in the history.
type secretValues struct {
	file  string
	stdin bool
}

func (v *secretValues) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&v.file, "file", "", "JSON file of the values, keys as the template names them")
	cmd.Flags().BoolVar(&v.stdin, "stdin", false, "read the values as JSON from the standard input")
}

func (v *secretValues) read(in io.Reader) (map[string]any, error) {
	if v.file != "" && v.stdin {
		return nil, errors.New("give --file or --stdin, not both")
	}
	flags := settingsFlags{file: v.file}
	if v.file != "" {
		return flags.read()
	}
	if !v.stdin {
		return nil, errors.New("give the values with --file or --stdin")
	}
	values := map[string]any{}
	if err := json.NewDecoder(io.LimitReader(in, 1<<20)).Decode(&values); err != nil {
		return nil, fmt.Errorf("the standard input is not a JSON object: %w", err)
	}
	return values, nil
}

func newSecretCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secret",
		Short: "Create, read, change, distribute and delete the configurations of the business unit",
		Long: `The configurations of Secret Manager: credentials, certificates, connection settings, each made
from a template that says which values it holds. A configuration is made available in an
environment by distributing it there. These commands do what the pages of the console do; the
values never come from the command line, only from a file or the standard input.`,
		Example: "  rmia secret templates\n  rmia secret create postgres-credentials orders-db --file db.json\n  rmia secret distribute orders-db --env prod",
	}
	cmd.AddCommand(
		newSecretTemplatesCommand(d), newSecretTemplateCommand(d), newSecretListCommand(d), newSecretShowCommand(d),
		newSecretRevealCommand(d), newSecretCreateCommand(d), newSecretSetCommand(d), newSecretDeleteCommand(d),
		newSecretDistributeCommand(d), newSecretDistributionsCommand(d), newSecretUndistributeCommand(d),
	)
	return cmd
}

const secretNeeds = "rmia login; rmia set-bu or --business-unit."

func newSecretTemplatesCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "templates",
		Short: "List the templates a configuration can be made from",
		Long: `Lists the templates a configuration can be made from, as the console offers them.

Needs:    ` + secretNeeds + `
Writes:   nothing.
Prints:   one line per template; with -o json, what the platform answered.
Next:     rmia secret template <template> for the values it holds.`,
		Example: "  rmia secret templates",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			templates, err := listTemplates(cmd.Context(), t)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, templates, func() {
				tw := table(w)
				fmt.Fprintln(tw, "TEMPLATE\tNAME\tSENSITIVE\tDESCRIPTION")
				for _, template := range templates {
					fmt.Fprintf(tw, "%s\t%s\t%v\t%s\n", template.Name, orDash(template.Alias), template.Sensitive, orDash(template.Description))
				}
				tw.Flush()
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newSecretTemplateCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "template <template>",
		Short: "Show the values a template holds",
		Long: `Shows the values a configuration of this template holds, as the fields of its form in the
console: the key to give in the JSON of rmia secret create, its label, whether it is required.

Needs:    ` + secretNeeds + `
Writes:   nothing.
Prints:   one line per value; with -o json, the template as the platform answered it.`,
		Example: "  rmia secret template postgres-credentials",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			template, err := readTemplate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, template, func() {
				fmt.Fprintf(w, "Template %s   %s\n", template.Name, template.Alias)
				if template.Sensitive {
					fmt.Fprintln(w, "  sensitive: its values are shown only by rmia secret reveal")
				}
				tw := table(w)
				fmt.Fprintln(tw, "KEY\tLABEL\tREQUIRED\tDESCRIPTION")
				for _, field := range template.UISchema {
					if field.UIType == "Ignore" {
						continue
					}
					required := field.Validate != nil && field.Validate.Required
					fmt.Fprintf(tw, "%s\t%s\t%v\t%s\n", field.JSONKey, orDash(field.Label), required, orDash(field.Description))
				}
				tw.Flush()
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newSecretListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var template string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the configurations of the business unit",
		Long: `Lists the configurations of the business unit, read template by template as the console reads
them. Their values are not shown. Those of the platform are open to every business unit: they
are distributed as any other, and cannot be revealed, changed nor deleted.

Needs:    ` + secretNeeds + `
Writes:   nothing.
Prints:   one line per configuration; with -o json, what the platform answered.`,
		Example: "  rmia secret list\n  rmia secret list --template tls-certificate",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			configs, err := listConfigs(cmd.Context(), t, template)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, configs, func() {
				if len(configs) == 0 {
					fmt.Fprintln(w, "No configuration. Create one with: rmia secret create <template> <name> --file values.json")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tTEMPLATE\tSENSITIVE\tPLATFORM\tDESCRIPTION")
				for _, config := range configs {
					fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%s\n", config.Name, config.Template.Name, config.Sensitive, config.Shared, orDash(config.Description))
				}
				tw.Flush()
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	cmd.Flags().StringVar(&template, "template", "", "keep the configurations of this template")
	return cmd
}

func newSecretShowCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Show a configuration and where it is distributed, without its values",
		Long: `Shows a configuration: its template, whether it is sensitive, the keys it holds, and the
distributions that carry it with their state. Its values are not shown: rmia secret reveal does.

Needs:    ` + secretNeeds + `
Writes:   nothing.
Prints:   the configuration; with -o json, what the platform answered.`,
		Example: "  rmia secret show orders-db",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			config, err := readConfig(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			properties, _ := propertiesOf(config.Properties)
			config.Properties = nil
			distributions, err := distributionsOf(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			keys := make([]string, 0, len(properties))
			for key := range properties {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			w := cmd.OutOrStdout()
			shown := map[string]any{"config": config, "keys": keys, "distributions": distributions}
			return out.print(w, shown, func() {
				fmt.Fprintf(w, "Configuration %s   template %s\n", config.Name, config.Template.Name)
				if config.Description != "" {
					fmt.Fprintf(w, "  %s\n", config.Description)
				}
				fmt.Fprintf(w, "  sensitive  %v\n", config.Sensitive)
				fmt.Fprintf(w, "  keys       %s\n", orDash(strings.Join(keys, ", ")))
				printDistributions(w, distributions)
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newSecretRevealCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "reveal <name>",
		Short: "Print the values of a configuration, sensitive ones included",
		Long: `Prints what a configuration holds, sensitive values included, as the Show values button of the
console. Run it only where the output stays private.

Needs:    ` + secretNeeds + ` The permission to read the values of the configuration.
Writes:   nothing.
Prints:   one line per value, key=value; with -o json, the values as JSON.`,
		Example: "  rmia secret reveal orders-db -o json > values.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			values, err := contentOf(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, values, func() {
				keys := make([]string, 0, len(values))
				for key := range values {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				for _, key := range keys {
					fmt.Fprintf(w, "%s=%s\n", key, shownValue(values[key]))
				}
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newSecretCreateCommand(d Deps) *cobra.Command {
	var s scope
	var values secretValues
	var alias, description string
	cmd := &cobra.Command{
		Use:   "create <template> <name>",
		Short: "Create a configuration from a template",
		Long: `Creates a configuration from a template, with the values of a JSON file or of the standard
input, keys as rmia secret template names them. It is not yet available in any environment.

Needs:    ` + secretNeeds + `
Writes:   the configuration in Secret Manager.
Prints:   a confirmation.
Again:    refused: the name is taken.
Next:     rmia secret distribute <name> --env <environment>.`,
		Example: "  rmia secret create postgres-credentials orders-db --file db.json\n  rmia secret create api-key partner-key --stdin < key.json",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			template, err := readTemplate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			properties, err := values.read(cmd.InOrStdin())
			if err != nil {
				return err
			}
			data, _ := json.Marshal(properties)
			body := map[string]any{
				"name":       args[1],
				"template":   map[string]string{"name": template.Name, "namespace": template.Namespace},
				"sensitive":  template.Sensitive,
				"properties": string(data),
			}
			if alias != "" {
				body["alias"] = alias
			}
			if description != "" {
				body["description"] = description
			}
			if err := t.call(cmd.Context(), http.MethodPost, "/secret/v1/project/configs", body, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Configuration %s created. Make it available with: rmia secret distribute %s --env <environment>\n", args[1], args[1])
			return nil
		},
	}
	s.bindBusinessUnit(cmd)
	values.bind(cmd)
	cmd.Flags().StringVar(&alias, "alias", "", "name shown in the console")
	cmd.Flags().StringVar(&description, "description", "", "what it is for")
	return cmd
}

func newSecretSetCommand(d Deps) *cobra.Command {
	var s scope
	var values secretValues
	cmd := &cobra.Command{
		Use:   "set <name>",
		Short: "Change values of a configuration",
		Long: `Changes values of a configuration: the keys given replace those it holds, the others stay. The
distributions carry the new values.

Needs:    ` + secretNeeds + ` The permission to read and change its values.
Writes:   the values of the configuration.
Prints:   a confirmation.
Again:    safe.`,
		Example: "  rmia secret set orders-db --file new-password.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			changes, err := values.read(cmd.InOrStdin())
			if err != nil {
				return err
			}
			current, err := contentOf(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			for key, value := range changes {
				current[key] = value
			}
			data, _ := json.Marshal(current)
			if err := t.call(cmd.Context(), http.MethodPut, t.path("/secret/v1/project/configs/%s", args[0]), map[string]any{"properties": string(data)}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Configuration %s changed\n", args[0])
			return nil
		},
	}
	s.bindBusinessUnit(cmd)
	values.bind(cmd)
	return cmd
}

func newSecretDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a configuration",
		Long: `Deletes a configuration. The integrations that read it no longer find it once their
distributions are gone.

Needs:    ` + secretNeeds + `
Writes:   nothing left of the configuration.
Prints:   a confirmation.
Again:    refused: it no longer exists.`,
		Example: "  rmia secret delete orders-db --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the configuration " + args[0])
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/secret/v1/project/configs/%s", args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Configuration %s deleted\n", args[0])
			return nil
		},
	}
	s.bindBusinessUnit(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(cmd, "yes")
	return cmd
}

func distributionsOf(ctx context.Context, t target, config string) ([]distribution, error) {
	var answer struct {
		Distributions []distribution `json:"distributions"`
	}
	path := "/secret/v1/project/distributions"
	if config != "" {
		path += "?config=" + url.QueryEscape(config)
	}
	err := t.call(ctx, http.MethodGet, path, nil, &answer)
	return answer.Distributions, err
}

func printDistributions(w io.Writer, distributions []distribution) {
	if len(distributions) == 0 {
		fmt.Fprintln(w, "  distributed nowhere")
		return
	}
	fmt.Fprintln(w, "\nDistributions")
	tw := table(w)
	fmt.Fprintln(tw, "  NAME\tSTATE\tCONFIGURATIONS\tTARGETS")
	for _, d := range distributions {
		label, signal := distributionReading(d)
		names := make([]string, len(d.Configs))
		for i, c := range d.Configs {
			names[i] = c.Name
		}
		targets := make([]string, len(d.Targets))
		for i, target := range d.Targets {
			targets[i] = target.ClusterName + "/" + target.Namespace
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", d.Name, mark(w, signal, label), strings.Join(names, ", "), strings.Join(targets, ", "))
	}
	tw.Flush()
}

type clusterPlace struct {
	ClusterName string `json:"clusterName"`
	Namespace   string `json:"namespace"`
}

// placesOf gives where an environment deploys: the cluster and namespace of each of its targets.
func placesOf(ctx context.Context, t target) ([]clusterPlace, error) {
	env, err := findEnvironment(ctx, t, t.env)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Targets []struct {
			Name    string       `json:"name"`
			Cluster clusterPlace `json:"cluster"`
		} `json:"targets"`
	}
	if err := t.call(ctx, http.MethodGet, "/cloud/v1/targets", nil, &answer); err != nil {
		return nil, err
	}
	var places []clusterPlace
	for _, wanted := range env.Targets {
		for _, listed := range answer.Targets {
			if listed.Name == wanted.Name {
				places = append(places, listed.Cluster)
			}
		}
	}
	if len(places) == 0 {
		return nil, fmt.Errorf("the environment %s deploys to no target: give it one first", t.env)
	}
	return places, nil
}

func newSecretDistributeCommand(d Deps) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "distribute <name>",
		Short: "Make a configuration available in the environment",
		Long: `Makes a configuration available in the environment, as Make available does in the console: it is
distributed to every target of the environment. The platform names the distribution after the
environment and the configuration, so that it never replaces the one of another configuration.

Needs:    ` + secretNeeds + ` rmia set-env or --env.
Writes:   the distribution of the configuration.
Prints:   the distribution made.
Again:    safe: the same distribution is applied again.`,
		Example: "  rmia secret distribute orders-db --env prod",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			config, err := readConfig(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			places, err := placesOf(cmd.Context(), t)
			if err != nil {
				return err
			}
			body := map[string]any{
				"name":    t.env,
				"configs": []map[string]string{{"name": config.Name, "namespace": config.Namespace}},
				"targets": places,
			}
			var answer struct {
				Distributions []string `json:"distributions"`
			}
			if err := t.call(cmd.Context(), http.MethodPost, "/secret/v1/project/distributions", body, &answer); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Configuration %s made available in %s (%s)\n", config.Name, t.env, strings.Join(answer.Distributions, ", "))
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}

func newSecretDistributionsCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "distributions [<name>]",
		Short: "List the distributions, of one configuration or of all",
		Long: `Lists the distributions of the business unit, or those carrying one configuration, with their
state: green once delivered, red when failed, gray otherwise.

Needs:    ` + secretNeeds + `
Writes:   nothing.
Prints:   one line per distribution; with -o json, what the platform answered.`,
		Example: "  rmia secret distributions\n  rmia secret distributions orders-db",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			config := ""
			if len(args) == 1 {
				config = args[0]
			}
			distributions, err := distributionsOf(cmd.Context(), t, config)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, distributions, func() { printDistributions(w, distributions) })
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newSecretUndistributeCommand(d Deps) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "undistribute <name>",
		Short: "Take a configuration out of the environment",
		Long: `Takes a configuration out of the environment: its distributions to the targets of the
environment are deleted. The integrations of the environment no longer find it.

Needs:    ` + secretNeeds + ` rmia set-env or --env.
Writes:   the distributions removed.
Prints:   the distributions removed.
Again:    refused: it is distributed there no more.`,
		Example: "  rmia secret undistribute orders-db --env prod",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			places, err := placesOf(cmd.Context(), t)
			if err != nil {
				return err
			}
			distributions, err := distributionsOf(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			inEnv := map[clusterPlace]bool{}
			for _, place := range places {
				inEnv[place] = true
			}
			var removed []string
			for _, dist := range distributions {
				hit := false
				for _, target := range dist.Targets {
					if inEnv[clusterPlace{target.ClusterName, target.Namespace}] {
						hit = true
					}
				}
				if !hit {
					continue
				}
				if err := t.call(cmd.Context(), http.MethodDelete, t.path("/secret/v1/project/distributions/%s", dist.Name), nil, nil); err != nil {
					return err
				}
				removed = append(removed, dist.Name)
			}
			if len(removed) == 0 {
				return fmt.Errorf("%s is not distributed in %s", args[0], t.env)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Configuration %s taken out of %s (%s)\n", args[0], t.env, strings.Join(removed, ", "))
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}
