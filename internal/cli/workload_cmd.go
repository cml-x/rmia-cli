package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/platform"
)

// workloadKind is a kind of object the console manages in an environment, each living in a
// KubeVela application of a collection of application-service: an integration, an API gateway,
// a messaging cluster… The commands of every kind are built from this description.
type workloadKind struct {
	command       string   // name of the command: integration, gateway, cluster…
	path          string   // full command, as in the examples: rmia integration, rmia api gateway
	one, many     string   // how people call it
	collection    string   // collection of application-service: integrations, api-gateways…
	groups        string   // collection of the groups it can be a component of, or none
	componentType string   // its type of component; none for a group
	console       string   // base path of the console app showing it, and answering /api/view
	view          string   // kind asked to that /api/view
	settings      string   // what --file and --set hold
	about         string   // the paragraph of the console that tells what it is
	proposed      bool     // the console proposes a name when none is given
	generated     bool     // the name is always the one the platform generates
	inGroup       string   // a group it can be added to (--group), or none
	isGroup       bool     // a group: bound to environments, holding other objects
	ofCluster     bool     // a user or a topic of a messaging cluster (--cluster)
	ofGateway     bool     // a model or a tool server of an AI gateway, named in its settings
	streams       bool     // needs RMIA Event Streams active in the environment
	example       string   // settings of an example create
	metrics       []string // the groups of metrics RMIA Observe keeps of it; none: it is not observed
	traced        bool     // RMIA Observe keeps its traces
}

// clusterLabel ties a user or a topic to its messaging cluster.
const clusterLabel = "cms.camelx.io/cluster"

// gatewayLabel ties a model or a tool server to its AI gateway, as its setting gateway does.
const gatewayLabel = "ai-manager/gateway"

// ofAIGateway tells an AI gateway from the other gateways.
func (k workloadKind) ofAIGateway() bool { return k.componentType == "ai-gateway" }

// ownerLabel is the label that ties the objects of this kind to another one.
func (k workloadKind) ownerLabel() string {
	if k.ofGateway {
		return gatewayLabel
	}
	return clusterLabel
}

// appState is an application of a collection with its state in the environment.
type appState struct {
	Name        string       `json:"name"`
	Alias       string       `json:"alias"`
	Description string       `json:"description"`
	Deployed    bool         `json:"deployed"`
	Phase       string       `json:"phase"`
	Label       string       `json:"label"`
	Signal      string       `json:"signal"`
	Detail      string       `json:"detail"`
	Problems    []appProblem `json:"problems"`
	// DeploymentStarted is when the last deployment started, which tells one from the next.
	DeploymentStarted string `json:"deploymentStarted"`
	Components        []struct {
		Name   string `json:"name"`
		Alias  string `json:"alias"`
		Type   string `json:"type"`
		Label  string `json:"label"`
		Signal string `json:"signal"`
	} `json:"components"`
}

type statesAnswer struct {
	Environment  string     `json:"environment"`
	Total        int        `json:"total"`
	Applications []appState `json:"applications"`
}

// listStates lists the applications of the kind, those of one owner when it is given.
func (k workloadKind) listStates(ctx context.Context, t target, owner string) (statesAnswer, error) {
	path := t.path("/platform/v1/%s/envs/%s/states", k.collection, t.env)
	if owner != "" {
		path += "?labels=" + url.QueryEscape(k.ownerLabel()+"="+owner)
	}
	var answer statesAnswer
	err := t.call(ctx, http.MethodGet, path, nil, &answer)
	return answer, err
}

// groupStates lists the groups the object can be a component of, with their state.
func (k workloadKind) groupStates(ctx context.Context, t target) (statesAnswer, error) {
	var answer statesAnswer
	if k.groups == "" {
		return answer, nil
	}
	err := t.call(ctx, http.MethodGet, t.path("/platform/v1/%s/envs/%s/states", k.groups, t.env), nil, &answer)
	return answer, err
}

// located is where an object lives: its application, its component in it, and the collection
// it is reached through, its own or, inside a group, the group's.
type located struct {
	app, component, collection string
	grouped                    bool
}

func (at located) String() string {
	if at.grouped {
		return at.app + "/" + at.component
	}
	return at.app
}

// locate finds an object of the environment by the name people know it by: the name of its
// application, its alias, or the name of its component; in a group, the name or alias of its
// component, or <group>/<component>.
func (k workloadKind) locate(ctx context.Context, t target, name string) (located, error) {
	if k.groups != "" {
		if group, component, ok := strings.Cut(name, "/"); ok {
			return located{app: group, component: component, collection: k.groups, grouped: true}, nil
		}
	}
	answer, err := k.listStates(ctx, t, "")
	if err != nil {
		return located{}, err
	}
	var found []located
	for _, app := range answer.Applications {
		hit := app.Name == name || strings.EqualFold(app.Alias, name)
		component := ""
		for _, c := range app.Components {
			if c.Name == name || k.view == "topic" && c.Name == topicComponentName(name) {
				hit, component = true, c.Name
			}
		}
		if hit {
			found = append(found, located{app: app.Name, component: component, collection: k.collection})
		}
	}
	groups, err := k.groupStates(ctx, t)
	if err != nil {
		return located{}, err
	}
	for _, group := range groups.Applications {
		for _, c := range group.Components {
			if c.Type == k.componentType && (c.Name == name || strings.EqualFold(c.Alias, name)) {
				found = append(found, located{app: group.Name, component: c.Name, collection: k.groups, grouped: true})
			}
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return located{}, fmt.Errorf("no %s %q in %s: list them with %s list", k.one, name, t.env, k.path)
	}
	apps := make([]string, len(found))
	for i, f := range found {
		apps[i] = f.String()
	}
	return located{}, fmt.Errorf("several %s are named %q in %s: give one of %s", k.many, name, t.env, strings.Join(apps, ", "))
}

// member is an object that is a component of a group.
type member struct {
	Group  string `json:"group"`
	Name   string `json:"name"`
	Alias  string `json:"alias,omitempty"`
	Label  string `json:"label"`
	Signal string `json:"signal"`
}

// membersOf gives the components of this type the groups hold, with their state.
func membersOf(groups statesAnswer, componentType string) []member {
	var members []member
	for _, group := range groups.Applications {
		for _, c := range group.Components {
			if c.Type == componentType {
				members = append(members, member{Group: group.Name, Name: c.Name, Alias: c.Alias, Label: c.Label, Signal: c.Signal})
			}
		}
	}
	return members
}

// groupPathOf gives the command of the groups of a kind: rmia group, rmia api group.
func groupPathOf(k workloadKind) string {
	if k.groups == "gateways" {
		return "rmia api group"
	}
	return "rmia group"
}

// componentOf gives the component of an object found by its application: the one that is not
// one of the policies the console adds with it.
func (k workloadKind) componentOf(ctx context.Context, t target, at located) (string, error) {
	if at.component != "" || k.isGroup {
		return at.component, nil
	}
	var state appState
	if err := t.call(ctx, http.MethodGet, t.path("/platform/v1/%s/%s/envs/%s/state", at.collection, at.app, t.env), nil, &state); err != nil {
		return "", err
	}
	for _, c := range state.Components {
		if !strings.HasSuffix(c.Type, "-policy") {
			return c.Name, nil
		}
	}
	return "", fmt.Errorf("%s holds no component", at.app)
}

// topicComponentName is the component of a topic: a component takes no dot, the console writes
// dashes for them.
func topicComponentName(topic string) string { return strings.ReplaceAll(topic, ".", "-") }

// requireStreams refuses, as the console does, while RMIA Event Streams is not active.
func requireStreams(ctx context.Context, t target) error {
	entry, err := readService(ctx, t, "event-streams")
	if err != nil {
		return err
	}
	if !entry.Configured || entry.State != "ready" {
		return fmt.Errorf("Event Streams is not active in %s: activate it with rmia service activate event-streams, then rmia service apply event-streams", t.env)
	}
	return nil
}

// a is the kind with its article: an integration, a topic.
func (k workloadKind) a() string {
	if strings.ContainsRune("aeiouAEIOU", rune(k.one[0])) {
		return "an " + k.one
	}
	return "a " + k.one
}

// capA is a, at the start of a sentence.
func (k workloadKind) capA() string { return strings.ToUpper(k.a()[:1]) + k.a()[1:] }

func (k workloadKind) longOf(text, needs, writes, prints, again, next string) string {
	var b strings.Builder
	b.WriteString(text)
	b.WriteString("\n\nNeeds:    " + needs)
	b.WriteString("\nWrites:   " + writes)
	b.WriteString("\nPrints:   " + prints)
	if again != "" {
		b.WriteString("\nAgain:    " + again)
	}
	if next != "" {
		b.WriteString("\nNext:     " + next)
	}
	return b.String()
}

func (k workloadKind) needs() string {
	needs := "rmia login; rmia set-bu; rmia set-env or --env"
	if k.streams {
		needs += "; RMIA Event Streams active in the environment"
	}
	return needs + "."
}

// newWorkloadCommand gives the commands of one kind.
func newWorkloadCommand(d Deps, k workloadKind) *cobra.Command {
	cmd := &cobra.Command{
		Use:   k.command,
		Short: "Create, apply, follow and delete the " + k.many + " of an environment",
		Long: k.about + "\n\nThese commands do what the pages of the console do, through the same API, so that what they\n" +
			"create shows in the console. " + k.capA() + " is named by the name of its application, its alias, or\n" +
			"the name of its component.",
		Example: fmt.Sprintf("  %s list\n  %s status <name>\n  %s apply <name> --wait 5m", k.path, k.path, k.path),
	}
	cmd.AddCommand(
		newWorkloadListCommand(d, k), newWorkloadStatusCommand(d, k), newWorkloadCreateCommand(d, k),
		newWorkloadApplyCommand(d, k), newWorkloadRecycleCommand(d, k), newWorkloadRollbackCommand(d, k), newWorkloadDeleteCommand(d, k),
	)
	cmd.AddCommand(newObserveCommands(d, k)...)
	if k.isGroup {
		cmd.AddCommand(newWorkloadBindCommand(d, k), newWorkloadUnbindCommand(d, k))
	} else {
		cmd.AddCommand(newWorkloadSetCommand(d, k), newWorkloadFieldsCommand(d, k), newWorkloadCapacityCommand(d, k))
	}
	if _, sized := k.scaling(); sized {
		cmd.AddCommand(newWorkloadScaleCommand(d, k))
	}
	if k.view == "integration" {
		cmd.AddCommand(newWorkloadSourceCommand(d, k))
	}
	if k.view == "gateway" {
		cmd.AddCommand(newGatewayListenerCommand(d, k))
	}
	return cmd
}

func newWorkloadListCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	var owner string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the " + k.many + " of the environment with their state",
		Long: k.longOf("Lists the "+k.many+" of the environment, each with its state as the console reads it.",
			k.needs(), "nothing.", "one line per "+k.one+"; with -o json, what the platform answered.", "", ""),
		Example: "  " + k.path + " list",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			answer, err := k.listStates(cmd.Context(), t, owner)
			if err != nil {
				return err
			}
			groups, err := k.groupStates(cmd.Context(), t)
			if err != nil {
				return err
			}
			inGroups := membersOf(groups, k.componentType)
			w := cmd.OutOrStdout()
			shown := any(answer)
			if k.groups != "" {
				shown = map[string]any{"environment": t.env, "applications": answer.Applications, "inGroups": inGroups}
			}
			return out.print(w, shown, func() {
				if len(answer.Applications)+len(inGroups) == 0 {
					fmt.Fprintf(w, "No %s in %s. Create one with: %s create\n", k.one, t.env, k.path)
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tAPPLICATION\tSTATE")
				for _, app := range answer.Applications {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", orDash(app.Alias), app.Name, mark(w, app.Signal, app.Label))
				}
				for _, member := range inGroups {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", orDash(member.Alias), member.Group+"/"+member.Name, mark(w, member.Signal, member.Label))
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	if k.ofCluster {
		cmd.Flags().StringVar(&owner, "cluster", "", "keep those of this messaging cluster")
		cmd.Example += "\n  " + k.path + " list --cluster bus"
	}
	if k.ofGateway {
		cmd.Flags().StringVar(&owner, "gateway", "", "keep those of this AI gateway, by the name of its component")
		cmd.Example += "\n  " + k.path + " list --gateway ai-gateway-x7k2p9"
	}
	return cmd
}

// view is what the detail page of an object shows, as the console app answers it at /api/view.
type view struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Alias       string `json:"alias"`
	Environment string `json:"environment"`
	Application string `json:"application"`
	Component   string `json:"component"`
	State       struct {
		Label  string `json:"label"`
		Signal string `json:"signal"`
		Detail string `json:"detail"`
	} `json:"state"`
	Problems    []string `json:"problems"`
	CurrentStep string   `json:"currentStep"`
	Revision    *struct {
		Name    string `json:"name"`
		Version any    `json:"version"`
	} `json:"revision"`
	Components []struct {
		Name       string   `json:"name"`
		Type       string   `json:"type"`
		Label      string   `json:"label"`
		Signal     string   `json:"signal"`
		Message    string   `json:"message"`
		Capacities []string `json:"capacities"`
	} `json:"components"`
	Instances []struct {
		Name     string `json:"name"`
		Label    string `json:"label"`
		Signal   string `json:"signal"`
		Ready    any    `json:"ready"`
		Restarts int    `json:"restarts"`
		Node     string `json:"node"`
	} `json:"instances"`
	Endpoints []struct {
		URL   string `json:"url"`
		Inner bool   `json:"inner"`
	} `json:"endpoints"`
	Details json.RawMessage `json:"details"`
	Page    string          `json:"page"`
}

// readView asks the console app what the detail page of an object shows, in one call.
func (k workloadKind) readView(ctx context.Context, d Deps, t target, name string) (json.RawMessage, view, error) {
	c, err := d.Context.Load()
	if err != nil {
		return nil, view{}, err
	}
	address := fmt.Sprintf("%s%s/api/view?kind=%s&name=%s&env=%s", strings.TrimRight(c.PlatformURL, "/"), k.console,
		url.QueryEscape(k.view), url.QueryEscape(name), url.QueryEscape(t.env))
	var raw json.RawMessage
	if err := t.call(ctx, http.MethodGet, address, nil, &raw); err != nil {
		return nil, view{}, err
	}
	var v view
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw, v, err
	}
	raw, err = v.countInstances(raw)
	return raw, v, err
}

// countInstances corrects a green state when an instance is not well: the platform stops looking
// at the instances once they are deployed, and does not see one that keeps stopping.
func (v *view) countInstances(raw json.RawMessage) (json.RawMessage, error) {
	if v.State.Signal != "green" {
		return raw, nil
	}
	worst := -1
	for i, instance := range v.Instances {
		if instance.Signal == "red" || instance.Signal == "orange" && (worst < 0 || v.Instances[worst].Signal != "red") {
			worst = i
		}
	}
	if worst < 0 {
		return raw, nil
	}
	bad := v.Instances[worst]
	v.State.Label, v.State.Signal = bad.Label, bad.Signal
	v.State.Detail = fmt.Sprintf("It is deployed, and its instance %s is not well.", bad.Name)
	var whole struct {
		State json.RawMessage `json:"state"`
	}
	if err := json.Unmarshal(raw, &whole); err != nil {
		return raw, err
	}
	state, err := json.Marshal(v.State)
	if err != nil {
		return raw, err
	}
	return bytes.Replace(raw, whole.State, state, 1), nil
}

func printView(w io.Writer, k workloadKind, v view, platformURL string, verbose bool) {
	title := v.Name
	if v.Alias != "" && v.Alias != v.Name {
		title = fmt.Sprintf("%s (%s)", v.Alias, v.Name)
	}
	fmt.Fprintf(w, "%s %s   %s\n", strings.ToUpper(k.one[:1])+k.one[1:], title, mark(w, v.State.Signal, v.State.Label))
	if v.State.Detail != "" {
		fmt.Fprintf(w, "  %s\n", v.State.Detail)
	}
	fmt.Fprintf(w, "  application  %s, component %s, environment %s\n", v.Application, orDash(v.Component), v.Environment)
	if v.CurrentStep != "" {
		fmt.Fprintf(w, "  step         %s\n", v.CurrentStep)
	}
	if v.Revision != nil {
		fmt.Fprintf(w, "  revision     %s (version %v)\n", v.Revision.Name, v.Revision.Version)
	}
	for _, problem := range v.Problems {
		if !verbose {
			fmt.Fprintf(w, "  problem      %s\n", shortLine(problem, 160))
			continue
		}
		for i, line := range messageLines(problem) {
			label := "problem"
			if i > 0 {
				label = ""
			}
			fmt.Fprintf(w, "  %-12s %s\n", label, line)
		}
	}
	printDetails(w, v.Details, verbose, fmt.Sprintf("%s status %s --verbose", k.path, v.Name))
	if len(v.Components) > 0 {
		fmt.Fprintln(w, "\nComponents")
		tw := table(w)
		fmt.Fprintln(tw, "  NAME\tTYPE\tSTATE\tCAPACITIES\tMESSAGE")
		for _, c := range v.Components {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", c.Name, c.Type, mark(w, c.Signal, c.Label), orDash(strings.Join(c.Capacities, ", ")), orDash(shortLine(c.Message, 80)))
		}
		tw.Flush()
	}
	if len(v.Instances) > 0 {
		fmt.Fprintln(w, "\nInstances")
		tw := table(w)
		fmt.Fprintln(tw, "  NAME\tPHASE\tREADY\tRESTARTS\tNODE")
		for _, i := range v.Instances {
			fmt.Fprintf(tw, "  %s\t%s\t%v\t%d\t%s\n", i.Name, mark(w, i.Signal, i.Label), i.Ready, i.Restarts, orDash(i.Node))
		}
		tw.Flush()
	}
	if len(v.Endpoints) > 0 {
		fmt.Fprintln(w, "\nEndpoints")
		for _, e := range v.Endpoints {
			reach := ""
			if e.Inner {
				reach = "   (cluster only)"
			}
			fmt.Fprintf(w, "  %s%s\n", e.URL, reach)
		}
	}
	if v.Page != "" {
		fmt.Fprintf(w, "\nIn the console: %s%s\n", strings.TrimRight(platformURL, "/"), v.Page)
	}
}

// shownValue writes a detail on one line: a text as it is, anything else as compact JSON.
func shownValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "-"
	case string:
		return orDash(v)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(data)
}

func newWorkloadStatusCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	var verbose bool
	cmd := &cobra.Command{
		Use:     "status <name>",
		Aliases: []string{"show"},
		Short:   "Show " + k.a() + " as its page in the console shows it",
		Long: k.longOf("Shows "+k.a()+" as its detail page in the console does, read in one call from the console:\n"+
			"its state in the environment, the problems the platform reports, the step under way, its last\n"+
			"revision, what is specific to it, its components, its instances (pods) and its endpoints."+aboutProbes(k),
			k.needs(), "nothing.", "the reading; with -o json, the whole answer of the console, for agents.", "", ""),
		Example: "  " + k.path + " status <name>\n  " + k.path + " status <name> --verbose\n  " + k.path + " status <name> -o json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			raw, v, err := k.readView(cmd.Context(), d, t, args[0])
			if err != nil {
				return err
			}
			c, _ := d.Context.Load()
			checks := k.readProbes(cmd.Context(), t, v)
			w := cmd.OutOrStdout()
			return out.print(w, checks.with(raw), func() {
				printView(w, k, v, c.PlatformURL, verbose)
				if checks != nil {
					fmt.Fprintln(w, "\nHealth checks")
					checks.print(w)
				}
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	cmd.Flags().BoolVar(&verbose, "verbose", false, "also show how the platform got there: the conditions one by one and the details kept for a diagnosis (text output; -o json gives everything)")
	return cmd
}

func newWorkloadCreateCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var settings settingsFlags
	var alias, description, group, cluster string
	var source integrationSource
	apply := workloadApply{wait: waitFlag{most: d.MaxWait}}
	use := "create [<name>]"
	if !k.proposed {
		use = "create <name>"
	}
	text := "Creates " + k.a() + " in the environment as the console's panel does: the same checks with the same\n" +
		"messages and the same settings"
	if k.console == "/agent-router" {
		text += "."
	} else {
		text += ", the same policies added with it."
	}
	if k.generated {
		text += " Its name is generated and\ncannot be chosen, as in the console: read it in the answer, and give --alias a name of your own."
	} else if k.proposed {
		text += " Without a name, it gets the one the console\nproposes."
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: "Create " + k.a() + " in the environment, as the console does",
		Long: k.longOf(text, k.needs(), "the "+k.one+" in the platform, bound to the environment.",
			"the application and the component created.", "refused when the name is taken.",
			k.path+" apply <name>, then "+k.path+" status <name>."),
		Example: "  " + k.path + " create" + k.example,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !k.proposed && len(args) == 0 {
				return fmt.Errorf("give the name of the %s", k.one)
			}
			if k.generated && len(args) == 1 {
				return fmt.Errorf("the name of an %s is generated and cannot be chosen: leave it out, and give --alias", k.one)
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if k.streams {
				if err := requireStreams(cmd.Context(), t); err != nil {
					return err
				}
			}
			properties, err := settings.read()
			if err != nil {
				return err
			}
			if k.view == "integration" {
				if properties, err = source.properties(cmd.Context(), t, properties); err != nil {
					return err
				}
			}
			env, err := findEnvironment(cmd.Context(), t, t.env)
			if err != nil {
				return err
			}
			body := map[string]any{"envName": t.env, "envAlias": env.Alias, "properties": properties}
			for key, value := range map[string]string{"alias": alias, "description": description, "cluster": cluster} {
				if value != "" {
					body[key] = value
				}
			}
			if len(args) == 1 {
				body["name"] = args[0]
			}
			var answer struct {
				Application string `json:"application"`
				Component   string `json:"component"`
			}
			at := located{collection: k.collection}
			path := t.path("/platform/v1/%s/create", k.collection)
			if group != "" {
				at = located{collection: k.groups, grouped: true}
				path = t.path("/platform/v1/%s/%s/create", k.groups, group)
			}
			if err := t.call(cmd.Context(), http.MethodPost, path, body, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			name := answer.Component
			if name == "" {
				name = answer.Application
			}
			fmt.Fprintf(w, "%s %s created in %s (application %s)\n", strings.ToUpper(k.one[:1])+k.one[1:], name, t.env, answer.Application)
			at.app, at.component = answer.Application, answer.Component
			if !apply.now {
				fmt.Fprintf(w, "Deploy it with: %s apply %s\n", k.path, at)
				return nil
			}
			return apply.run(cmd, d, k, t, at)
		},
	}
	s.bindEnv(cmd)
	settings.bind(cmd, "settings of the "+k.one)
	cmd.Flags().StringVar(&alias, "alias", "", "name shown in the console (default: the name)")
	cmd.Flags().StringVar(&description, "description", "", "what it is for")
	if k.inGroup != "" {
		cmd.Flags().StringVar(&group, "group", "", "add it to this "+k.inGroup+" instead of an application of its own")
	}
	if k.ofCluster {
		cmd.Flags().StringVar(&cluster, "cluster", "", "messaging cluster it belongs to")
		requireFlags(cmd, "cluster")
	}
	if k.view == "integration" {
		source.bind(cmd)
	}
	apply.bind(cmd)
	return cmd
}

// workloadApply deploys an object as the Apply button of the console does.
type workloadApply struct {
	now, force bool
	lastBuild  bool
	workflow   string
	wait       waitFlag
}

func (a *workloadApply) bind(cmd *cobra.Command) {
	if cmd.Name() == "create" {
		cmd.Flags().BoolVar(&a.now, "apply", false, "deploy it once created, as rmia ... apply does")
	}
	cmd.Flags().StringVar(&a.workflow, "workflow", "", "component to run the workflow of its component, workflow-<environment>-<component>, or the name of a workflow (default: the workflow of the environment)")
	cmd.Flags().BoolVar(&a.force, "force", false, "start even while a deployment is under way")
	a.wait.bind(cmd)
}

// steadyReads is how many times an integration deployed is read again before it is said to run:
// one that cannot start its routes stops some seconds after its container started.
const steadyReads = 2

func (a *workloadApply) run(cmd *cobra.Command, d Deps, k workloadKind, t target, at located) error {
	statePath := t.path("/platform/v1/%s/%s/envs/%s/state", at.collection, at.app, t.env)
	var former appState
	if a.wait.timeout > 0 {
		if err := t.call(cmd.Context(), http.MethodGet, statePath, nil, &former); err != nil {
			return err
		}
	}
	body := map[string]any{"force": a.force}
	if a.workflow != "" {
		body["workflow"] = a.workflow
	}
	if at.grouped {
		body["component"] = at.component
	}
	action := "apply"
	if a.lastBuild {
		if a.workflow != "" {
			return errors.New("give --last-build or --workflow, not both")
		}
		action = "redeploy"
	}
	var answer struct {
		Workflow string `json:"workflow"`
		Build    string `json:"build"`
	}
	if err := t.call(cmd.Context(), http.MethodPost, t.path("/platform/v1/%s/%s/envs/%s/%s", at.collection, at.app, t.env, action), body, &answer); err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "Applying %s in %s with %s\n", at, t.env, answer.Workflow)
	if answer.Build != "" {
		fmt.Fprintf(w, "Starting the image of the build %s, without building\n", answer.Build)
	}
	var last appState
	var v view
	reads := 0
	err := a.wait.until(cmd.Context(), func(ctx context.Context) (bool, error) {
		last, v = appState{}, view{}
		if err := t.call(ctx, http.MethodGet, statePath, nil, &last); err != nil {
			return false, err
		}
		if !newDeployment(former.DeploymentStarted, last.DeploymentStarted) || last.Signal == "blue" {
			reads = 0
			return false, nil
		}
		if last.Signal != "green" {
			return true, nil
		}
		// The state of the platform stands when the instances cannot be read.
		_, v, _ = k.readView(ctx, d, t, at.String())
		reads++
		if v.State.Signal == "red" {
			return true, nil
		}
		return len(v.Instances) == 0 || k.collection != "integrations" && k.collection != "capsules" || reads > steadyReads, nil
	})
	if confirming := reads > 0 && last.Signal == "green" && cmd.Context().Err() == nil; err != nil && !confirming {
		return err
	}
	if a.wait.timeout > 0 {
		if last.Signal == "green" && (v.State.Signal == "red" || v.State.Signal == "orange") {
			last.Label, last.Signal, last.Detail = v.State.Label, v.State.Signal, v.State.Detail
		} else {
			last.Detail = ""
		}
		fmt.Fprintf(w, "%s   %s\n", at, mark(w, last.Signal, last.Label))
		if last.Detail != "" {
			fmt.Fprintf(w, "  %s Look further with: %s status %s\n", last.Detail, k.path, at)
		}
		for _, problem := range last.Problems {
			fmt.Fprintf(w, "  problem  %s: %s\n", problem.Title, problem.Message)
		}
	}
	return nil
}

func newWorkloadApplyCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	apply := workloadApply{wait: waitFlag{most: d.MaxWait}}
	about, example := "", "  "+k.path+" apply <name> --wait 5m\n  "+k.path+" apply <name> --workflow component"
	if k.componentType == "integration" {
		about = "\n\nWith --last-build, the image of the last successful build is started again with the current\n" +
			"settings, and nothing is built: when the build succeeded and the deployment did not. The next\n" +
			"apply without it builds from the source."
		example += "\n  " + k.path + " apply <name> --last-build --wait 5m"
	}
	cmd := &cobra.Command{
		Use:   "apply <name>",
		Short: "Deploy " + k.a() + " in the environment, as the Apply button does",
		Long: k.longOf("Deploys "+k.a()+" in the environment, started as from the console. The workflow is the one of\n"+
			"the environment, workflow-<environment>; --workflow component runs the one of its component."+about,
			k.needs(), "a new revision of the "+k.one+", deployed.", "the workflow run; with --wait, the state once settled.",
			"safe; every apply deploys a new revision, even with nothing changed. Refused while a\n          deployment is under way, unless --force.", k.path+" status <name>."),
		Example: example,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			return apply.run(cmd, d, k, t, at)
		},
	}
	s.bindEnv(cmd)
	apply.bind(cmd)
	if k.componentType == "integration" {
		cmd.Flags().BoolVar(&apply.lastBuild, "last-build", false, "start the image of the last successful build again, without building")
	}
	return cmd
}

func newWorkloadRecycleCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var yes bool
	after := ""
	if k.ofAIGateway() {
		after = "\n\nThe instances of an AI gateway finish the calls under way: they can take up to six minutes to go."
	}
	cmd := &cobra.Command{
		Use:   "recycle <name>",
		Short: "Undeploy " + k.a() + " from the environment, keeping its settings",
		Long: k.longOf("Undeploys "+k.a()+" from the environment, as the Undeploy entry of the console: what it runs\n"+
			"is stopped and removed, its settings stay. When something deployed there depends on it, the topics\n"+
			"of a cluster, the models of a provider or the APIs of an integration, their list is given first.\n"+
			"Nothing is undeployed without --yes."+after,
			k.needs(), "nothing deployed of it in the environment.", "a confirmation.", "safe.",
			k.path+" apply <name> to deploy it again, or "+k.path+" delete <name> --yes."),
		Example: "  " + k.path + " recycle <name>\n  " + k.path + " recycle <name> --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			if at.grouped {
				return fmt.Errorf("%s is part of the %s %s, which is undeployed as a whole: %s recycle %s", at, k.inGroup, at.app, groupPathOf(k), at.app)
			}
			if !yes {
				if err := refuseWithDependents(cmd.Context(), t, at); err != nil {
					return err
				}
				return fmt.Errorf("nothing is undeployed: what %s runs in %s would stop, and its settings would stay. Confirm with --yes", at, t.env)
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/platform/v1/%s/%s/envs/%s/recycle", at.collection, at.app, t.env), map[string]any{}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s undeployed from %s\n", at.app, t.env)
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm that what it runs is stopped, and what depends on it with it")
	return cmd
}

// dependentsOf names what is deployed in the environment and needs an application.
func dependentsOf(ctx context.Context, t target, at located) ([]string, error) {
	var answer struct {
		Dependents []struct {
			Name  string `json:"name"`
			Alias string `json:"alias"`
			Type  string `json:"type"`
		} `json:"dependents"`
	}
	err := t.call(ctx, http.MethodGet, t.path("/platform/v1/%s/%s/envs/%s/dependents", at.collection, at.app, t.env), nil, &answer)
	var refused *platform.APIError
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		// A platform that does not know the question yet.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(answer.Dependents))
	for _, dependent := range answer.Dependents {
		names = append(names, fmt.Sprintf("%s (%s)", orElseText(dependent.Alias, dependent.Name), dependent.Type))
	}
	return names, nil
}

// refuseWithDependents says what stops working with an application, when something does.
func refuseWithDependents(ctx context.Context, t target, at located) error {
	names, err := dependentsOf(ctx, t, at)
	if err != nil {
		return fmt.Errorf("what depends on %s could not be read: %w; --yes undeploys it without the check", at.app, err)
	}
	if len(names) == 0 {
		return nil
	}
	return fmt.Errorf("nothing is undeployed: %d deployed objects depend on it and would stop working: %s. Confirm with --yes",
		len(names), strings.Join(names, ", "))
}

func newWorkloadRollbackCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "rollback <name> <revision>",
		Short: "Deploy an earlier revision of " + k.a() + " again",
		Long: k.longOf("Deploys an earlier revision of "+k.a()+" again in the environment, with the settings it had. The\n"+
			"settings shown in the console stay the last ones saved: the next apply deploys those.",
			k.needs(), "a deployment of the revision.", "the revision being deployed.",
			"refused while that revision is the one deployed.",
			k.path+" status <name>."),
		Example: "  " + k.path + " rollback <name> <revision>",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			if at.grouped {
				return fmt.Errorf("%s is part of the %s %s, which goes back as a whole: %s rollback %s", at, k.inGroup, at.app, groupPathOf(k), at.app)
			}
			revision := t.path("/platform/v1/%s/%s/revisions/%s", at.collection, at.app, args[1])
			var former struct {
				Environment string `json:"envName"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, revision, nil, &former); err != nil {
				return fmt.Errorf("revision %s of %s: %w", args[1], at.app, err)
			}
			if former.Environment != "" && former.Environment != t.env {
				return fmt.Errorf("revision %s was deployed in the environment %s, not in %s", args[1], former.Environment, t.env)
			}
			if err := t.call(cmd.Context(), http.MethodPost, revision+"/rollback", map[string]any{}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Revision %s of %s is being deployed in %s\n", args[1], at.app, t.env)
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}

func newWorkloadDeleteCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var yes bool
	named := k.ofAIGateway() || k.componentType == "ai-provider"
	left := ""
	if named {
		left = "\n\nWhat names it is not deleted: a model without its provider stays deployed and answers with an\n" +
			"error. The deployed objects that still name it are listed once it is deleted."
	}
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete " + k.a() + " that runs nowhere",
		Long: k.longOf("Deletes "+k.a()+" with its settings. As in the console, it is refused while the "+k.one+" is\n"+
			"deployed in an environment: recycle it from all environments first."+left,
			k.needs(), "nothing left of the "+k.one+".", "a confirmation.", "refused: it no longer exists.", ""),
		Example: "  " + k.path + " delete <name> --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed(k.one + " " + args[0])
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			var orphans []string
			var unread error
			if named {
				orphans, unread = dependentsOf(cmd.Context(), t, at)
			}
			if at.grouped {
				err = t.call(cmd.Context(), http.MethodDelete, t.path("/platform/v1/%s/%s/components/%s", at.collection, at.app, at.component), nil, nil)
			} else {
				err = t.call(cmd.Context(), http.MethodPost, t.path("/platform/v1/%s/%s/remove", at.collection, at.app), nil, nil)
			}
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "%s deleted\n", args[0])
			switch {
			case unread != nil:
				fmt.Fprintf(w, "What still names it in %s could not be read: %v\n", t.env, unread)
			case len(orphans) > 0:
				fmt.Fprintf(w, "Still named in %s by: %s. Change or delete them: they no longer work as they are.\n", t.env, strings.Join(orphans, ", "))
			}
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(cmd, "yes")
	return cmd
}

// componentProperties reads the settings of a component as the platform gives them: a JSON
// object, or the same object written in a string.
func componentProperties(raw json.RawMessage) (map[string]any, error) {
	properties := map[string]any{}
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return properties, nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		if strings.TrimSpace(text) == "" {
			return properties, nil
		}
		raw = json.RawMessage(text)
	}
	if err := json.Unmarshal(raw, &properties); err != nil {
		return nil, err
	}
	return properties, nil
}

// withGateway keeps the label of the AI gateway in step with the setting gateway. The platform
// replaces the labels as a whole: the others are sent back as they are.
func withGateway(labels map[string]string, properties map[string]any) map[string]string {
	kept := maps.Clone(labels)
	if kept == nil {
		kept = map[string]string{}
	}
	delete(kept, gatewayLabel)
	if gateway, _ := properties["gateway"].(string); strings.TrimSpace(gateway) != "" {
		kept[gatewayLabel] = strings.TrimSpace(gateway)
	}
	return kept
}

func newWorkloadSetCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var settings settingsFlags
	var source integrationSource
	cmd := &cobra.Command{
		Use:   "set <name>",
		Short: "Change the settings of " + k.a(),
		Long: k.longOf("Changes the settings of "+k.a()+": the keys given replace those it has, the others stay.\n"+
			"Nothing is deployed until it is applied.",
			k.needs(), "the settings of the "+k.one+".", "a confirmation.", "safe.", k.path+" apply <name>."),
		Example: "  " + k.path + " set <name> --file settings.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			changes, err := settings.read()
			if err != nil {
				return err
			}
			if k.view == "integration" {
				if changes, err = source.properties(cmd.Context(), t, changes); err != nil {
					return err
				}
			}
			if len(changes) == 0 {
				return errors.New("nothing to change: give --file or --set")
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			component, err := k.componentOf(cmd.Context(), t, at)
			if err != nil {
				return err
			}
			var current struct {
				ComponentType string            `json:"componentType"`
				Properties    json.RawMessage   `json:"properties"`
				Labels        map[string]string `json:"labels"`
			}
			path := t.path("/platform/v1/%s/%s/components/%s", at.collection, at.app, component)
			if err := t.call(cmd.Context(), http.MethodGet, path, nil, &current); err != nil {
				return err
			}
			merged, err := componentProperties(current.Properties)
			if err != nil {
				return fmt.Errorf("the settings of %s cannot be read: %w", component, err)
			}
			for key, value := range changes {
				merged[key] = value
			}
			data, _ := json.Marshal(merged)
			body := map[string]any{"componentType": current.ComponentType, "properties": string(data)}
			if k.ofGateway {
				body["labels"] = withGateway(current.Labels, merged)
			}
			if err := t.call(cmd.Context(), http.MethodPut, path, body, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Settings of %s changed. Deploy them with: %s apply %s\n", component, k.path, args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	settings.bind(cmd, "settings to change")
	if k.view == "integration" {
		source.bind(cmd)
	}
	return cmd
}

func newWorkloadFieldsCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "fields",
		Short: "List the settings " + k.a() + " accepts, with their values",
		Long: k.longOf("Lists the fields of the form of "+k.a()+" in the console: key, whether required, default, and the\n"+
			"values a choice accepts. The keys are those to give with --set or in --file.",
			"rmia login; rmia set-bu.", "nothing.", "one line per field; with -o json, the fields with their types and limits.", "",
			k.path+" create or "+k.path+" set."),
		Example: "  " + k.path + " fields\n  " + k.path + " fields -o json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			var answer struct {
				Fields []capacityField `json:"fields"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/platform/v1/definitions/%s/fields?type=component", k.componentType), nil, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() { printFields(w, answer.Fields) })
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newWorkloadCapacityCommand(d Deps, k workloadKind) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capacity",
		Short: "List, set or reset the capacities of " + k.a() + " in the environment",
		Long: "A capacity adds a behaviour to " + k.a() + " (resources, replicas, headers…). As in the console, it is\n" +
			"set for one environment and taken into account at the next apply. The capacities " + k.a() + "\n" +
			"can have are listed by " + k.path + " capacity list.",
		Example: "  " + k.path + " capacity list <name>\n  " + k.path + " capacity set <name> <capacity> --file settings.json\n  " + k.path + " capacity reset <name> <capacity>",
	}
	cmd.AddCommand(newWorkloadCapacityListCommand(d, k), newWorkloadCapacitySetCommand(d, k), newWorkloadCapacityResetCommand(d, k))
	return cmd
}

func newWorkloadCapacityListCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	var only string
	cmd := &cobra.Command{
		Use:   "list <name>",
		Short: "List the capacities " + k.a() + " can have, enabled or not, with their settings",
		Long: k.longOf("Lists the capacities "+k.a()+" can have in the environment, whether each is enabled, and its\n"+
			"settings. With --capacity, one of them only, with the fields its settings take.",
			k.needs(), "nothing.", "one line per capacity; with --capacity, its settings and its fields.", "", k.path+" capacity set <name> <capacity>."),
		Example: "  " + k.path + " capacity list <name>\n  " + k.path + " capacity list <name> --capacity <capacity>",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			path, err := capacitiesPath(cmd.Context(), t, k.part(), args[0])
			if err != nil {
				return err
			}
			return printCapacities(cmd, t, &out, path, args[0], only)
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().StringVar(&only, "capacity", "", "show this capacity only, with the fields its settings take")
	out.bind(cmd)
	return cmd
}

func newWorkloadCapacitySetCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var settings settingsFlags
	cmd := &cobra.Command{
		Use:   "set <name> <capacity>",
		Short: "Enable or change a capacity of " + k.a() + " in the environment",
		Long: k.longOf("Enables a capacity of "+k.a()+" in the environment, or changes its settings, bound to the deploy\n"+
			"step of the environment as the console binds it.",
			k.needs(), "the capacity, for this environment.", "a confirmation.", "safe: the settings are replaced.", k.path+" apply <name>."),
		Example: "  " + k.path + " capacity set <name> <capacity> --set replicas=2",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			properties, err := settings.read()
			if err != nil {
				return err
			}
			if k.ofAIGateway() && args[1] == "listeners" {
				if err := firstIsHTTP(properties["listeners"]); err != nil {
					return err
				}
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			component, err := k.componentOf(cmd.Context(), t, at)
			if err != nil {
				return err
			}
			path := t.path("/platform/v1/%s/%s/envs/%s/components/%s/capacities/%s", at.collection, at.app, t.env, component, args[1])
			if err := t.call(cmd.Context(), http.MethodPut, path, map[string]any{"properties": properties}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Capacity %s of %s set in %s. Deploy it with: %s apply %s\n", args[1], component, t.env, k.path, args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	settings.bind(cmd, "settings of the capacity")
	return cmd
}

func newWorkloadCapacityResetCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "reset <name> <capacity>",
		Short: "Take back what was set for a capacity in the environment",
		Long: k.longOf("Takes back the setting of a capacity made for the environment: the "+k.one+" has it again as it is\n"+
			"set for all environments, or not at all.",
			k.needs(), "the setting removed.", "a confirmation.", "refused when nothing is set.", k.path+" apply <name>."),
		Example: "  " + k.path + " capacity reset <name> <capacity>",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			component, err := k.componentOf(cmd.Context(), t, at)
			if err != nil {
				return err
			}
			path := t.path("/platform/v1/%s/%s/envs/%s/components/%s/traits/%s", at.collection, at.app, t.env, component, args[1])
			if err := t.call(cmd.Context(), http.MethodDelete, path, nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Capacity %s of %s reset in %s\n", args[1], component, t.env)
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}

func newWorkloadBindCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "bind <name>",
		Short: "Bind " + k.a() + " to the environment",
		Long: k.longOf("Binds "+k.a()+" to the environment, so that it can be deployed there, as the console does when\n"+
			"a group is opened in another environment.",
			k.needs(), "the binding.", "a confirmation.", "refused: it is bound already.", k.path+" apply <name>."),
		Example: "  " + k.path + " bind <name> --env staging",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			body := map[string]any{"appName": args[0], "name": t.env}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/platform/v1/%s/%s/envs", k.collection, args[0]), body, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s bound to %s\n", args[0], t.env)
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}

func newWorkloadUnbindCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "unbind <name>",
		Short: "Take " + k.a() + " out of the environment",
		Long: k.longOf("Takes "+k.a()+" out of the environment, as the Remove environment entry of the console: what it\n"+
			"runs there is removed with it.",
			k.needs(), "the binding removed.", "a confirmation.", "refused: it is not bound.", ""),
		Example: "  " + k.path + " unbind <name> --env staging",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/platform/v1/%s/%s/envs/%s", k.collection, args[0], t.env), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s taken out of %s\n", args[0], t.env)
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}
