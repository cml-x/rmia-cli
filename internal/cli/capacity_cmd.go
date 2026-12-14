package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
)

var capacityKinds = []string{"service", "link", "policy", "destination"}

type capacityField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	Required    bool   `json:"required"`
	Default     any    `json:"default,omitempty"`
}

type capacityEntry struct {
	Capacity    string          `json:"capacity"`
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	Enabled     bool            `json:"enabled"`
	Settings    map[string]any  `json:"settings"`
	Fields      []capacityField `json:"fields"`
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
	tw := table(w)
	for _, field := range capacity.Fields {
		required := ""
		if field.Required {
			required = "required"
		}
		def := ""
		if field.Default != nil {
			data, _ := json.Marshal(field.Default)
			def = "default " + string(data)
		}
		fmt.Fprintf(tw, "    %s\t%s\t%s\t%s\t%s\n", field.Key, field.Label, required, def, field.Description)
	}
	tw.Flush()
}

const capacityParts = `The part is given as <kind>/<name>:
  service/<service>        a service: integration-engine, event-streams, logging, secret-service
  link/<link>              a private link
  policy/<policy>          a network policy
  destination/<name>       a destination of the logs`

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

` + capacityParts,
		Example: `  rmia capacity list service/integration-engine
  rmia capacity show service/integration-engine cis-registry
  rmia capacity enable service/integration-engine cis-registry --file registry.json
  rmia capacity disable destination/loki-main loki-tls`,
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

` + capacityParts + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per capacity; with -o json, the capacities with the fields of their forms.`,
		Example: `  rmia capacity list service/logging
  rmia capacity list link/erp -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, name, err := partArg(args[0], capacityKinds)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Application string          `json:"application"`
				Component   string          `json:"component"`
				Capacities  []capacityEntry `json:"capacities"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/capacities/%s/%s", t.env, kind, name), nil, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				if len(answer.Capacities) == 0 {
					fmt.Fprintf(w, "%s offers no capacity\n", args[0])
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
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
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

` + capacityParts + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   the capacity and its fields; with -o json, what the platform answered.`,
		Example: `  rmia capacity show service/integration-engine cis-registry
  rmia capacity show policy/web np-ingress-rules -o json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, name, err := partArg(args[0], capacityKinds)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var capacity capacityEntry
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/capacities/%s/%s/%s", t.env, kind, name, args[1]), nil, &capacity); err != nil {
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
	cmd := &cobra.Command{
		Use:   "disable <kind>/<name> <capacity>",
		Short: "Disable a capacity, removing it and its settings",
		Long: `Removes a capacity and its settings from a part, as Reset does in the console.

` + capacityParts + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   removes the capacity from the platform.
Prints:   that the capacity is disabled, or that it was not enabled.
Again:    safe.
Next:     apply the part.`,
		Example: `  rmia capacity disable destination/loki-main loki-tls`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
	return cmd
}
