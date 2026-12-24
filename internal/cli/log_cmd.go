package cli

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
)

var destinationKinds = []string{"default", "loki", "elasticsearch", "opensearch", "kafka", "datadog", "splunk-hec", "http", "openobserve"}

type logEntry struct {
	Name          string   `json:"name"`
	Alias         string   `json:"alias,omitempty"`
	ComponentType string   `json:"componentType"`
	Kind          string   `json:"kind,omitempty"`
	Destinations  []string `json:"destinations,omitempty"`
	State         string   `json:"state"`
	Label         string   `json:"label"`
	Signal        string   `json:"signal"`
	Message       string   `json:"message,omitempty"`
}

func newLogCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Send the logs of an environment somewhere: destinations and flows of the Log Exporter",
		Long: `The Log Exporter of an environment (rmia service activate logging) sends its logs to
destinations, through flows: a destination says where (the platform, Loki, Elasticsearch,
OpenSearch, Kafka, Datadog, Splunk, HTTP, OpenObserve); a flow says which destinations get the
logs. These commands do what the Logging page of the console does. Changes take effect once
the Log Exporter is applied (rmia service apply logging).`,
		Example: `  rmia log destination create default
  rmia log destination create loki --file loki.json
  rmia log flow create --destination default-ab12cd
  rmia service apply logging --wait 5m`,
	}
	cmd.AddCommand(newLogDestinationCommand(d), newLogFlowCommand(d))
	return cmd
}

func printLogEntries(cmd *cobra.Command, out *outputFlag, entries []logEntry, flows bool) error {
	w := cmd.OutOrStdout()
	return out.print(w, entries, func() {
		if len(entries) == 0 {
			if flows {
				fmt.Fprintln(w, "No flow. Add one with: rmia log flow create --destination <destination>")
			} else {
				fmt.Fprintln(w, "No destination. Add one with: rmia log destination create default")
			}
			return
		}
		tw := table(w)
		if flows {
			fmt.Fprintln(tw, "NAME\tALIAS\tDESTINATIONS\tSTATE\tMESSAGE")
		} else {
			fmt.Fprintln(tw, "NAME\tALIAS\tKIND\tSTATE\tMESSAGE")
		}
		for _, entry := range entries {
			third := entry.Kind
			if flows {
				third = strings.Join(entry.Destinations, ", ")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", entry.Name, orDash(entry.Alias), orDash(third), mark(w, entry.Signal, entry.Label), orDash(entry.Message))
		}
		tw.Flush()
	})
}

const logNeeds = `Needs:    rmia login; rmia set-bu; rmia set-env or --env; the Log Exporter activated
          (rmia service activate logging).`

func newLogDestinationCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "destination",
		Short: "List, add and remove where the logs of an environment go",
		Long: `Destinations of the Log Exporter. Kinds: ` + strings.Join(destinationKinds, ", ") + `. The default one
keeps the logs on the platform and takes no setting; the others take the settings of their
form in the console, given with --file or --set.`,
		Example: `  rmia log destination list
  rmia log destination create default
  rmia log destination delete loki-x1y2z3 --yes`,
	}

	var listScope scope
	var listOut outputFlag
	list := &cobra.Command{
		Use:   "list",
		Short: "List the destinations of the logs, with their state",
		Long: `Lists the destinations with the state the console shows: gray Pending until deployed, green
Working, orange Not working with its message.

` + logNeeds + `
Writes:   nothing.
Prints:   one line per destination; with -o json, what the platform answered.`,
		Example: `  rmia log destination list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := listScope.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Destinations []logEntry `json:"destinations"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/logging/destinations", t.env), nil, &answer); err != nil {
				return err
			}
			return printLogEntries(cmd, &listOut, answer.Destinations, false)
		},
	}
	listScope.bindEnv(list)
	listOut.bind(list)

	var createScope scope
	var settings settingsFlags
	var name, alias string
	create := &cobra.Command{
		Use:   "create <kind>",
		Short: "Add a destination for the logs",
		Long: `Adds a destination to the Log Exporter, as the console's panel does. Kinds: ` + strings.Join(destinationKinds, ", ") + `.
Without --name, the console's name is drawn: <kind>-<six characters>; without --alias, the
label of the kind is shown. The default destination keeps the logs on the platform, under the
alias of the environment.

` + logNeeds + `
Writes:   the destination in the platform.
Prints:   the name of the destination.
Again:    adds another destination.
Next:     rmia log flow create --destination <name>, then rmia service apply logging.`,
		Example: `  rmia log destination create default
  rmia log destination create loki --name loki-main --file loki.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !contains(destinationKinds, args[0]) {
				return fmt.Errorf("no destination %q: the kinds are %s", args[0], strings.Join(destinationKinds, ", "))
			}
			props, err := settings.read()
			if err != nil {
				return err
			}
			t, err := createScope.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			body := map[string]any{"kind": args[0], "properties": props}
			if name != "" {
				body["name"] = name
			}
			if alias != "" {
				body["alias"] = alias
			}
			var created struct {
				Name string `json:"name"`
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/logging/destinations", t.env), body, &created); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Destination %s added. Send logs to it with: rmia log flow create --destination %s\n", created.Name, created.Name)
			return nil
		},
	}
	create.Flags().StringVar(&name, "name", "", "name: lowercase letters, digits and dashes, at most 63 (default <kind>-<six characters>)")
	create.Flags().StringVar(&alias, "alias", "", "name shown in the console (default the label of the kind)")
	settings.bind(create, "settings of the destination")
	createScope.bindEnv(create)

	var deleteScope scope
	var yes bool
	remove := &cobra.Command{
		Use:   "delete <name>",
		Short: "Remove a destination of the logs",
		Long: `Removes a destination from the Log Exporter, as the console does; the next apply of the Log
Exporter takes it away. Flows that still name it keep its name.
--yes stands for the confirmation.

` + logNeeds + `
Writes:   removes the destination from the platform.
Prints:   that it is removed.
Again:    a destination already removed is not found.
Next:     rmia service apply logging.`,
		Example: `  rmia log destination delete loki-x1y2z3 --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the destination " + args[0])
			}
			t, err := deleteScope.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/environments/%s/logging/destinations/%s", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Destination %s removed. Apply it with: rmia service apply logging\n", args[0])
			return nil
		},
	}
	deleteScope.bindEnv(remove)
	remove.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(remove, "yes")

	cmd.AddCommand(list, create, remove)
	return cmd
}

func newLogFlowCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "flow",
		Short: "List, add and remove the flows that send the logs to destinations",
		Long: `Flows of the Log Exporter: each sends the logs of the environment to one or more destinations
of it, with the settings of its form in the console (parser, filter, enrichment) given with
--file or --set.`,
		Example: `  rmia log flow list
  rmia log flow create --destination default-ab12cd
  rmia log flow delete flow-a1b2c3 --yes`,
	}

	var listScope scope
	var listOut outputFlag
	list := &cobra.Command{
		Use:   "list",
		Short: "List the log flows, with their destinations and state",
		Long: `Lists the flows with their destinations and the state the console shows: gray Pending until
deployed, green Working, orange Not working with its message.

` + logNeeds + `
Writes:   nothing.
Prints:   one line per flow; with -o json, what the platform answered.`,
		Example: `  rmia log flow list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := listScope.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Flows []logEntry `json:"flows"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/logging/flows", t.env), nil, &answer); err != nil {
				return err
			}
			return printLogEntries(cmd, &listOut, answer.Flows, true)
		},
	}
	listScope.bindEnv(list)
	listOut.bind(list)

	var createScope scope
	var settings settingsFlags
	var name, alias string
	var destinations []string
	create := &cobra.Command{
		Use:   "create",
		Short: "Add a flow sending the logs to destinations",
		Long: `Adds a flow, as the console's panel does: it sends the logs to the destinations given, at least
one, all of the Log Exporter (rmia log destination list). Without --name, the console's name
is drawn: flow-<six characters>; without --alias, Log Flow is shown.

` + logNeeds + `
Writes:   the flow in the platform.
Prints:   the name of the flow.
Again:    adds another flow.
Next:     rmia service apply logging --wait 5m.`,
		Example: `  rmia log flow create --destination default-ab12cd
  rmia log flow create --destination loki-main --destination default-ab12cd --file flow.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(destinations) == 0 {
				return errors.New("select at least one destination with --destination")
			}
			props, err := settings.read()
			if err != nil {
				return err
			}
			t, err := createScope.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			body := map[string]any{"destinations": destinations, "properties": props}
			if name != "" {
				body["name"] = name
			}
			if alias != "" {
				body["alias"] = alias
			}
			var created struct {
				Name string `json:"name"`
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/logging/flows", t.env), body, &created); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Flow %s added. Apply it with: rmia service apply logging --wait 5m\n", created.Name)
			return nil
		},
	}
	create.Flags().StringArrayVar(&destinations, "destination", nil, "destination the flow sends the logs to; repeat it for several")
	create.Flags().StringVar(&name, "name", "", "name: lowercase letters, digits and dashes, at most 63 (default flow-<six characters>)")
	create.Flags().StringVar(&alias, "alias", "", "name shown in the console (default Log Flow)")
	settings.bind(create, "settings of the flow")
	createScope.bindEnv(create)

	var deleteScope scope
	var yes bool
	remove := &cobra.Command{
		Use:   "delete <name>",
		Short: "Remove a log flow",
		Long: `Removes a flow from the Log Exporter, as the console does; the next apply of the Log Exporter
takes it away.
--yes stands for the confirmation.

` + logNeeds + `
Writes:   removes the flow from the platform.
Prints:   that it is removed.
Again:    a flow already removed is not found.
Next:     rmia service apply logging.`,
		Example: `  rmia log flow delete flow-a1b2c3 --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the flow " + args[0])
			}
			t, err := deleteScope.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/environments/%s/logging/flows/%s", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Flow %s removed. Apply it with: rmia service apply logging\n", args[0])
			return nil
		},
	}
	deleteScope.bindEnv(remove)
	remove.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(remove, "yes")

	cmd.AddCommand(list, create, remove)
	return cmd
}
