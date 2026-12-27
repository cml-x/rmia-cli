package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

var capacityKinds = []string{"service", "link", "policy", "destination"}

// capacityReadKinds adds the objects deployed in the environment, whose capacities are set by
// their own command: rmia integration capacity set.
var capacityReadKinds = append(slices.Clone(capacityKinds), workloadParts()...)

// workloadParts names the kinds of objects that have capacities, as in a part: api-gateway.
func workloadParts() []string {
	var parts []string
	for _, k := range partKinds() {
		parts = append(parts, k.part())
	}
	return parts
}

func partKinds() []workloadKind {
	kinds := []workloadKind{integrationKind}
	for _, k := range slices.Concat(apiKinds, streamKinds, aiKinds) {
		if !k.isGroup {
			kinds = append(kinds, k)
		}
	}
	return kinds
}

// part is the kind in a part and in the MCP tools: integration, api-gateway, stream-topic.
func (k workloadKind) part() string {
	return strings.ReplaceAll(strings.TrimPrefix(k.path, "rmia "), " ", "-")
}

// capacitiesPath is where the capacities of a part are read.
func capacitiesPath(ctx context.Context, t target, kind, name string) (string, error) {
	for _, k := range partKinds() {
		if k.part() != kind {
			continue
		}
		at, err := k.locate(ctx, t, name)
		if err != nil {
			return "", err
		}
		component, err := k.componentOf(ctx, t, at)
		if err != nil {
			return "", err
		}
		return t.path("/platform/v1/%s/%s/envs/%s/components/%s/capacities", at.collection, at.app, t.env, component), nil
	}
	return t.path("/cloud/v1/environments/%s/capacities/%s/%s", t.env, kind, name), nil
}

type capacityOption struct {
	Value any    `json:"value"`
	Label string `json:"label"`
}

type capacityField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	Required    bool   `json:"required"`
	Default     any    `json:"default,omitempty"`

	Options   []capacityOption `json:"options,omitempty"`
	Min       *float64         `json:"min,omitempty"`
	Max       *float64         `json:"max,omitempty"`
	MinLength *int             `json:"minLength,omitempty"`
	MaxLength *int             `json:"maxLength,omitempty"`
	Pattern   string           `json:"pattern,omitempty"`
	Fields    []capacityField  `json:"fields,omitempty"`
}

type capacityEntry struct {
	Capacity    string          `json:"capacity"`
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	Enabled     bool            `json:"enabled"`
	SetFor      string          `json:"setFor,omitempty"`
	Settings    map[string]any  `json:"settings"`
	Fields      []capacityField `json:"fields,omitempty"`
}

// partArg reads <kind>/<name>, a part of the environment, the kind being one of kinds.
func partArg(arg string, kinds []string) (string, string, error) {
	kind, name, ok := strings.Cut(arg, "/")
	if !ok || name == "" || !contains(kinds, kind) {
		return "", "", fmt.Errorf("give the part as <kind>/<name>, the kinds being %s: such as service/integration-engine or link/erp", strings.Join(kinds, ", "))
	}
	return kind, name, nil
}

func enabledLabel(enabled bool) string {
	if enabled {
		return "Enabled"
	}
	return "Disabled"
}

func printCapacity(cmd *cobra.Command, capacity capacityEntry) {
	w := cmd.OutOrStdout()
	signal := "gray"
	if capacity.Enabled {
		signal = "green"
	}
	fmt.Fprintf(w, "%s (%s)   %s\n", capacity.Label, capacity.Capacity, mark(w, signal, enabledLabel(capacity.Enabled)))
	if capacity.Description != "" {
		fmt.Fprintf(w, "  %s\n", capacity.Description)
	}
	if len(capacity.Settings) > 0 {
		data, _ := json.MarshalIndent(capacity.Settings, "  ", "  ")
		fmt.Fprintf(w, "  settings  %s\n", data)
	}
	if len(capacity.Fields) == 0 {
		return
	}
	fmt.Fprintln(w, "  fields:")
	printFields(w, capacity.Fields)
}

// printFields writes one line per field, those inside a field under its key: limits.cpu.
func printFields(w io.Writer, fields []capacityField) {
	tw := table(w)
	var rows func(prefix string, fields []capacityField)
	rows = func(prefix string, fields []capacityField) {
		for _, field := range fields {
			required := ""
			if field.Required {
				required = "required"
			}
			def := ""
			if field.Default != nil {
				data, _ := json.Marshal(field.Default)
				def = "default " + string(data)
			}
			accepted := ""
			if len(field.Options) > 0 {
				values := make([]string, 0, len(field.Options))
				for _, option := range field.Options {
					values = append(values, fmt.Sprint(option.Value))
				}
				accepted = "one of " + strings.Join(values, ", ")
			}
			fmt.Fprintf(tw, "    %s\t%s\t%s\t%s\t%s\t%s\n", prefix+field.Key, field.Label, required, def, accepted, field.Description)
			rows(prefix+field.Key+".", field.Fields)
		}
	}
	rows("", fields)
	tw.Flush()
}

const capacityParts = `The part is given as <kind>/<name>:
  service/<service>        a service: integration-engine, event-streams, logging, secret-service
  link/<link>              a private link
  policy/<policy>          a network policy
  destination/<name>       a destination of the logs`

const capacityReadParts = capacityParts + `
  integration/<name>       an integration
  api-gateway/<name>       an object of API Manager; also api-upstream, api-instance, api-auth-gateway
  stream-cluster/<name>    an object of Event Streams; also stream-user, stream-topic
  ai-gateway/<name>        an object of Agent Router; also ai-provider, ai-model, ai-tool`

func newCapacityCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capacity",
		Short: "List, enable, change and disable the capacities of a part of an environment",
		Long: `A capacity adds what a part of an environment can do: the registry of the Integration Engine,
the TLS of a log destination, the rules of a network policy. Each part offers the capacities its
page in the console offers, each with the fields of its form. Enabling saves the capacity with
its settings; disabling removes it, as Reset does in the console. A change takes effect once
the part is applied (rmia service apply, rmia link apply, rmia policy apply, or rmia service
apply logging for a destination).

list and show also read the capacities of an integration, an API object or a messaging object.
Those are set and taken back by the command of the object, such as rmia integration capacity set.

` + capacityReadParts,
		Example: `  rmia capacity list service/integration-engine
  rmia capacity show service/integration-engine cis-registry
  rmia capacity enable service/integration-engine cis-registry --file registry.json
  rmia capacity disable destination/loki-main loki-tls --yes`,
	}
	cmd.AddCommand(newCapacityListCommand(d), newCapacityShowCommand(d), newCapacityEnableCommand(d), newCapacityDisableCommand(d))
	return cmd
}

func newCapacityListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list <kind>/<name>",
		Short: "List the capacities a part offers, enabled or not, with their settings",
		Long: `Lists the capacities the part offers, as its page in the console: label, whether it is enabled,
and its settings. rmia capacity show gives the fields of the form of one.

` + capacityReadParts + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per capacity; with -o json, the capacities with the fields of their forms.`,
		Example: `  rmia capacity list service/logging
  rmia capacity list link/erp -o json
  rmia capacity list integration/orders`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, name, err := partArg(args[0], capacityReadKinds)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			path, err := capacitiesPath(cmd.Context(), t, kind, name)
			if err != nil {
				return err
			}
			return printCapacities(cmd, t, &out, path, args[0], "")
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

// printCapacities lists the capacities read at path; only keeps one of them.
func printCapacities(cmd *cobra.Command, t target, out *outputFlag, path, of, only string) error {
	var answer struct {
		Application string          `json:"application"`
		Component   string          `json:"component"`
		Capacities  []capacityEntry `json:"capacities"`
	}
	if only != "" {
		path += "/" + url.PathEscape(only)
		var capacity capacityEntry
		if err := t.call(cmd.Context(), http.MethodGet, path, nil, &capacity); err != nil {
			return err
		}
		return out.print(cmd.OutOrStdout(), capacity, func() { printCapacity(cmd, capacity) })
	}
	if err := t.call(cmd.Context(), http.MethodGet, path, nil, &answer); err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	return out.print(w, answer, func() {
		if len(answer.Capacities) == 0 {
			fmt.Fprintf(w, "%s offers no capacity\n", of)
			return
		}
		tw := table(w)
		fmt.Fprintln(tw, "TRAIT\tLABEL\tSTATE\tSETTINGS")
		for _, capacity := range answer.Capacities {
			settings := "-"
			if len(capacity.Settings) > 0 {
				data, _ := json.Marshal(capacity.Settings)
				settings = string(data)
			}
			signal := "gray"
			if capacity.Enabled {
				signal = "green"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", capacity.Capacity, capacity.Label, mark(w, signal, enabledLabel(capacity.Enabled)), settings)
		}
		tw.Flush()
	})
}

func newCapacityShowCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "show <kind>/<name> <capacity>",
		Short: "Show a capacity with the fields of its form",
		Long: `Shows one capacity of a part: whether it is enabled, its settings, and the fields of its form in
the console (key, label, whether required, default, description). The keys are those to give
to rmia capacity enable with --set or in --file.

` + capacityReadParts + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   the capacity and its fields; with -o json, what the platform answered.`,
		Example: `  rmia capacity show service/integration-engine cis-registry
  rmia capacity show policy/web np-ingress-rules -o json
  rmia capacity show integration/orders c-build`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, name, err := partArg(args[0], capacityReadKinds)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			path, err := capacitiesPath(cmd.Context(), t, kind, name)
			if err != nil {
				return err
			}
			var capacity capacityEntry
			if err := t.call(cmd.Context(), http.MethodGet, path+t.path("/%s", args[1]), nil, &capacity); err != nil {
				return err
			}
			return out.print(cmd.OutOrStdout(), capacity, func() { printCapacity(cmd, capacity) })
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newCapacityEnableCommand(d Deps) *cobra.Command {
	var s scope
	var settings settingsFlags
	cmd := &cobra.Command{
		Use:   "enable <kind>/<name> <capacity>",
		Short: "Enable a capacity with its settings, or change the settings of one enabled",
		Long: `Saves a capacity as its form in the console does: added when it is not enabled; when it is, the
settings given replace the former ones as a whole. The keys are the fields of rmia capacity show.

` + capacityParts + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   the capacity in the platform.
Prints:   that the capacity is enabled or changed.
Again:    safe; the last settings given hold.
Next:     apply the part: rmia service apply <service>, rmia link apply <link>, rmia policy apply <policy>,
          rmia service apply logging for a destination.`,
		Example: `  rmia capacity enable service/integration-engine cis-registry --file registry.json
  rmia capacity enable service/logging logging-collector-resources --set <key>=<value>`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, name, err := partArg(args[0], capacityKinds)
			if err != nil {
				return err
			}
			props, err := settings.read()
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Created bool `json:"created"`
			}
			path := t.path("/cloud/v1/environments/%s/capacities/%s/%s/%s", t.env, kind, name, args[1])
			if err := t.call(cmd.Context(), http.MethodPut, path, map[string]any{"properties": props}, &answer); err != nil {
				return err
			}
			verb := "changed"
			if answer.Created {
				verb = "enabled"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Capacity %s %s on %s. It takes effect once %s is applied.\n", args[1], verb, args[0], args[0])
			return nil
		},
	}
	settings.bind(cmd, "settings of the capacity")
	s.bindEnv(cmd)
	return cmd
}

func newCapacityDisableCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "disable <kind>/<name> <capacity>",
		Short: "Disable a capacity, removing it and its settings",
		Long: `Removes a capacity and its settings from a part, as Reset does in the console.

` + capacityParts + `
--yes stands for the confirmation.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   removes the capacity from the platform.
Prints:   that the capacity is disabled, or that it was not enabled.
Again:    safe.
Next:     apply the part.`,
		Example: `  rmia capacity disable destination/loki-main loki-tls --yes`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the capacity " + args[1] + " of " + args[0])
			}
			kind, name, err := partArg(args[0], capacityKinds)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Removed bool `json:"removed"`
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/environments/%s/capacities/%s/%s/%s", t.env, kind, name, args[1]), nil, &answer); err != nil {
				return err
			}
			if answer.Removed {
				fmt.Fprintf(cmd.OutOrStdout(), "Capacity %s disabled on %s. It takes effect once %s is applied.\n", args[1], args[0], args[0])
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Capacity %s was not enabled on %s; nothing changed\n", args[1], args[0])
			}
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm that the capacity and its settings are removed")
	requireFlags(cmd, "yes")
	return cmd
}
