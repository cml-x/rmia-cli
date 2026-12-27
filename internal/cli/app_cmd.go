package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// The application of the platform behind a part of an environment, read as the detail pages of
// the console read an application. Every subcommand reads; none changes anything.

var appKinds = append([]string{"service", "link", "policy", "destination", "flow", "app"}, objectParts()...)

// objectKinds are the objects by the name of their kind in a part, the one of the MCP tools.
func objectKinds() map[string]workloadKind {
	kinds := map[string]workloadKind{"integration-group": integrationGroupKind, "integration": integrationKind}
	for _, k := range slices.Concat(apiKinds, streamKinds, aiKinds) {
		kinds[k.part()] = k
	}
	return kinds
}

func objectParts() []string { return slices.Sorted(maps.Keys(objectKinds())) }

const appParts = `The part is given as <kind>/<name>:
  service/<service>        a service: integration-engine, event-streams, logging, secret-service
  link/<link>              a private link
  policy/<policy>          a network policy
  destination/<name>       a destination of the logs
  flow/<name>              a flow of the logs
  integration/<name>       an integration; also integration-group
  api-gateway/<name>       an object of API Manager; also api-upstream, api-instance, api-auth-gateway,
                           api-group
  stream-cluster/<name>    an object of Event Streams; also stream-user, stream-topic
  ai-gateway/<name>        an object of Agent Router; also ai-provider, ai-model, ai-tool
  app/<application>        any application of the environment, by its name or its alias

An object that is part of a group is read with the application of its group.`

const appNeeds = `Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.`

type appWhere struct {
	Kind              string `json:"kind"`
	Name              string `json:"name"`
	Environment       string `json:"environment"`
	Application       string `json:"application"`
	Component         string `json:"component"`
	SharedApplication bool   `json:"sharedApplication"`
}

type reading struct {
	Label  string `json:"label"`
	Signal string `json:"signal"`
}

type appProblem struct {
	Source  string `json:"source"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

type appSummary struct {
	appWhere
	reading
	Alias        string       `json:"alias"`
	Description  string       `json:"description"`
	Environments []string     `json:"environments"`
	Phase        string       `json:"phase"`
	State        string       `json:"state"`
	Detail       string       `json:"detail"`
	Problems     []appProblem `json:"problems"`
	CurrentStep  *struct {
		Name    string `json:"name"`
		Phase   string `json:"phase"`
		Message string `json:"message"`
	} `json:"currentStep"`
	Revision *struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
	} `json:"revision"`
	Deployment *struct {
		reading
		Revision  string `json:"revision"`
		StartTime string `json:"startTime"`
		EndTime   string `json:"endTime"`
	} `json:"deployment"`
	Counts struct {
		Components int `json:"components"`
		Resources  int `json:"resources"`
	} `json:"counts"`
}

type appStep struct {
	reading
	Name    string    `json:"name"`
	Type    string    `json:"type"`
	Message string    `json:"message"`
	Started string    `json:"started"`
	Ended   string    `json:"ended"`
	Steps   []appStep `json:"steps"`
}

// appRead reads one view of the application behind a part: the answer goes out as it is with
// -o json, or is read into v and printed by text.
func appRead(d Deps, s *scope, out *outputFlag, cmd *cobra.Command, part, section, query string, v any, text func(io.Writer)) error {
	kind, name, err := partArg(part, appKinds)
	if err != nil {
		return err
	}
	t, err := s.inEnv(cmd.Context(), d)
	if err != nil {
		return err
	}
	if k, ok := objectKinds()[kind]; ok {
		at, err := k.locate(cmd.Context(), t, name)
		if err != nil {
			return err
		}
		kind, name = "app", at.app
	}
	path := t.path("/cloud/v1/environments/%s/apps/%s/%s", t.env, kind, name) + section + query
	var raw json.RawMessage
	if err := t.call(cmd.Context(), http.MethodGet, path, nil, &raw); err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	asJSON, err := out.json()
	if err != nil {
		return err
	}
	if asJSON {
		var pretty any
		if err := json.Unmarshal(raw, &pretty); err != nil {
			return err
		}
		return out.print(w, pretty, nil)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return err
	}
	text(w)
	return nil
}

func printWhere(w io.Writer, where appWhere) {
	fmt.Fprintf(w, "Application %s", where.Application)
	if where.Component != "" {
		fmt.Fprintf(w, ", component %s", where.Component)
	}
	fmt.Fprintf(w, " (environment %s)\n", where.Environment)
	if where.SharedApplication {
		fmt.Fprintln(w, "  This application holds other parts too: what follows covers them all.")
	}
}

func newAppCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "app",
		Short: "Read the application of the platform behind a part of an environment",
		Long: `Every part of an environment (a service, a private link, a network policy, a destination or a
flow of the logs) lives in an application of the platform, a KubeVela application. These
commands read that application as the detail pages of the console do: its state, its
components, the Kubernetes resources it deployed, its instances (pods) and their containers,
its endpoints, its revisions, its workflow and the deployments it ran. They change nothing.

` + appParts + `

States carry the label of the console and a signal: green, orange, red, blue while something
moves, gray otherwise. Every subcommand takes -o json, which gives the answer of the platform.`,
		Example: `  rmia app show service/integration-engine
  rmia app instances service/integration-engine
  rmia app instance service/integration-engine <pod>
  rmia app resource link/erp ConfigMap erp-handover -o json
  rmia app deployments policy/web`,
	}
	cmd.AddCommand(
		newAppShowCommand(d), newAppComponentsCommand(d), newAppResourcesCommand(d), newAppResourceCommand(d),
		newAppInstancesCommand(d), newAppInstanceCommand(d), newAppEndpointsCommand(d), newAppRevisionsCommand(d),
		newAppWorkflowCommand(d), newAppDeploymentsCommand(d), newAppDeploymentCommand(d),
	)
	return cmd
}

type appCommand struct {
	use, short, long, example string
	args                      int
	bind                      func(*cobra.Command)
	run                       func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error
}

// longOf puts the parts and the needs between the description and what the command prints.
func longOf(long string) string {
	text, prints, _ := strings.Cut(long, "\nPrints:")
	return text + "\n\n" + appParts + "\n\n" + appNeeds + "\nPrints:" + prints
}

func (c appCommand) build() *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:     c.use,
		Short:   c.short,
		Long:    longOf(c.long),
		Example: c.example,
		Args:    cobra.ExactArgs(c.args),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.run(cmd, args, &s, &out)
		},
	}
	if c.bind != nil {
		c.bind(cmd)
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newAppShowCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "show <kind>/<name>",
		short: "Show the application behind a part and where it stands",
		long: `Shows the application the part lives in, its component, and its state in the environment with
the label of the console (Running, Applying, Waiting for resources, Retrying after an error,
Deployment failed, Not healthy...), what the platform reports as wrong, its last revision and
deployment, and how many components and resources it holds.
Prints:   the application and its state.`,
		example: `  rmia app show service/logging
  rmia app show link/erp -o json`,
		args: 1,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v appSummary
			return appRead(d, s, out, cmd, args[0], "", "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				fmt.Fprintf(w, "  state        %s\n", mark(w, v.Signal, v.Label))
				if v.Detail != "" {
					fmt.Fprintf(w, "               %s\n", v.Detail)
				}
				fmt.Fprintf(w, "  phase        %s\n", orDash(v.Phase))
				if v.CurrentStep != nil {
					fmt.Fprintf(w, "  step         %s (%s) %s\n", v.CurrentStep.Name, v.CurrentStep.Phase, v.CurrentStep.Message)
				}
				if v.Revision != nil {
					fmt.Fprintf(w, "  revision     %s (version %d)\n", v.Revision.Name, v.Revision.Version)
				}
				if v.Deployment != nil {
					fmt.Fprintf(w, "  deployment   %s, started %s, ended %s\n", mark(w, v.Deployment.Signal, v.Deployment.Label), orDash(v.Deployment.StartTime), orDash(v.Deployment.EndTime))
				}
				fmt.Fprintf(w, "  bound to     %s\n", orDash(strings.Join(v.Environments, ", ")))
				fmt.Fprintf(w, "  holds        %d components, %d resources\n", v.Counts.Components, v.Counts.Resources)
				for _, problem := range v.Problems {
					fmt.Fprintf(w, "  problem      %s: %s\n", problem.Title, problem.Message)
				}
			})
		},
	}.build()
}

func newAppComponentsCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "components <kind>/<name>",
		short: "List the components of the application, with their state",
		long: `Lists the components of the application with their type, namespace, cluster, capacities and
state as the console's list shows it (Healthy, Unhealthy, In progress, Failed, Not deployed).
The component of the part is marked with *.
Prints:   one line per component.`,
		example: `  rmia app components service/logging`,
		args:    1,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Components []struct {
					reading
					Name       string   `json:"name"`
					Type       string   `json:"type"`
					Part       bool     `json:"part"`
					Namespace  string   `json:"namespace"`
					Cluster    string   `json:"cluster"`
					Message    string   `json:"message"`
					Capacities []string `json:"capacities"`
				} `json:"components"`
			}
			return appRead(d, s, out, cmd, args[0], "/components", "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				tw := table(w)
				fmt.Fprintln(tw, "\tCOMPONENT\tTYPE\tSTATE\tNAMESPACE\tCLUSTER\tCAPACITIES\tMESSAGE")
				for _, c := range v.Components {
					marker := ""
					if c.Part {
						marker = "*"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", marker, c.Name, c.Type, mark(w, c.Signal, c.Label), orDash(c.Namespace), orDash(c.Cluster), orDash(strings.Join(c.Capacities, ", ")), orDash(c.Message))
				}
				tw.Flush()
			})
		},
	}.build()
}

func newAppResourcesCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "resources <kind>/<name>",
		short: "List the Kubernetes resources the application deployed",
		long: `Lists the resources the application deployed in the environment: kind, API version, name,
namespace and cluster. rmia app resource reads one as it is now in the cluster.
Prints:   one line per resource.`,
		example: `  rmia app resources link/erp`,
		args:    1,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Resources []struct {
					Kind, APIVersion, Name, Namespace, Cluster string
				} `json:"resources"`
			}
			return appRead(d, s, out, cmd, args[0], "/resources", "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				if len(v.Resources) == 0 {
					fmt.Fprintln(w, "  No resource deployed in this environment.")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "KIND\tNAME\tAPI VERSION\tNAMESPACE\tCLUSTER")
				for _, r := range v.Resources {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Kind, r.Name, r.APIVersion, orDash(r.Namespace), orDash(r.Cluster))
				}
				tw.Flush()
			})
		},
	}.build()
}

func newAppResourceCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "resource <kind>/<name> <resource kind> <resource name>",
		short: "Read one resource the application deployed, as it is in the cluster",
		long: `Reads one resource the application deployed, as it is now in the cluster (through VelaQL,
application-resource-detail-view), with its spec and status. The resource kind and name are
those of rmia app resources.
Prints:   the resource as JSON, or that it is no longer in the cluster.`,
		example: `  rmia app resource link/erp ConfigMap erp-handover
  rmia app resource service/integration-engine Deployment camel-k-operator -o json`,
		args: 3,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Kind    string         `json:"kind"`
				Name    string         `json:"name"`
				Present bool           `json:"present"`
				Object  map[string]any `json:"object"`
			}
			section := "/resources/" + url.PathEscape(args[1]) + "/" + url.PathEscape(args[2])
			return appRead(d, s, out, cmd, args[0], section, "", &v, func(w io.Writer) {
				if !v.Present {
					fmt.Fprintf(w, "%s %s was deployed by %s but is no longer in the cluster\n", v.Kind, v.Name, v.Application)
					return
				}
				data, _ := json.MarshalIndent(v.Object, "", "  ")
				fmt.Fprintln(w, string(data))
			})
		},
	}.build()
}

type appInstance struct {
	reading
	Name      string `json:"name"`
	Component string `json:"component"`
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster"`
	Node      string `json:"node"`
	IP        string `json:"ip"`
	Created   string `json:"created"`
	Revision  string `json:"revision"`
	Workload  string `json:"workload"`
}

func newAppInstancesCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "instances <kind>/<name>",
		short: "List the instances (pods) of the application",
		long: `Lists the pods the application runs (VelaQL component-pod-view), those of the component of the
part when it has one, with their phase as the console colours it: Running green, Pending
orange, Failed red. A part that only configures the cluster, such as a network policy, runs none.
Prints:   one line per instance.`,
		example: `  rmia app instances service/integration-engine`,
		args:    1,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Instances []appInstance `json:"instances"`
			}
			return appRead(d, s, out, cmd, args[0], "/instances", "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				if len(v.Instances) == 0 {
					fmt.Fprintln(w, "  No instance runs.")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "INSTANCE\tCOMPONENT\tPHASE\tNODE\tCREATED\tWORKLOAD")
				for _, i := range v.Instances {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", i.Name, orDash(i.Component), mark(w, i.Signal, i.Label), orDash(i.Node), orDash(i.Created), orDash(i.Workload))
				}
				tw.Flush()
			})
		},
	}.build()
}

func newAppInstanceCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "instance <kind>/<name> <instance>",
		short: "Show one instance with its containers and events",
		long: `Shows one pod of the application (VelaQL pod-view): each container with its state as the console
words it (Running, Waiting: <reason>, Terminated: <reason>), its restarts, image and resources,
and the events Kubernetes reported for the pod.
Prints:   the instance, its containers, then its events.`,
		example: `  rmia app instance service/integration-engine camel-k-operator-5d8f7c9b4-x2k8l`,
		args:    2,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Instance   appInstance `json:"instance"`
				Containers []struct {
					reading
					Name     string `json:"name"`
					Image    string `json:"image"`
					Restarts int    `json:"restarts"`
					Started  string `json:"started"`
					CPU      string `json:"cpu"`
					Memory   string `json:"memory"`
				} `json:"containers"`
				Events []struct {
					Type, Signal, Reason, Message, Time string
				} `json:"events"`
			}
			return appRead(d, s, out, cmd, args[0], "/instances/"+url.PathEscape(args[1]), "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				fmt.Fprintf(w, "Instance %s   %s\n", v.Instance.Name, mark(w, v.Instance.Signal, v.Instance.Label))
				fmt.Fprintf(w, "  node %s, ip %s, created %s\n\n", orDash(v.Instance.Node), orDash(v.Instance.IP), orDash(v.Instance.Created))
				tw := table(w)
				fmt.Fprintln(tw, "CONTAINER\tSTATE\tRESTARTS\tCPU\tMEMORY\tIMAGE")
				for _, c := range v.Containers {
					fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n", c.Name, mark(w, c.Signal, c.Label), c.Restarts, orDash(c.CPU), orDash(c.Memory), orDash(c.Image))
				}
				tw.Flush()
				if len(v.Events) == 0 {
					return
				}
				fmt.Fprintln(w)
				tw = table(w)
				fmt.Fprintln(tw, "EVENT\tREASON\tTIME\tMESSAGE")
				for _, e := range v.Events {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", mark(w, e.Signal, e.Type), orDash(e.Reason), orDash(e.Time), orDash(e.Message))
				}
				tw.Flush()
			})
		},
	}.build()
}

func newAppEndpointsCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "endpoints <kind>/<name>",
		short: "List the addresses the application answers on",
		long: `Lists the endpoints of the services of the application (VelaQL service-endpoints-view): component,
service, host, port, protocol, and whether the address is only reachable inside the cluster.
Prints:   one line per endpoint.`,
		example: `  rmia app endpoints service/event-streams`,
		args:    1,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Endpoints []struct {
					Component, Service, Host, Protocol, Path, Cluster string
					Port                                              int
					Inner                                             bool
				} `json:"endpoints"`
			}
			return appRead(d, s, out, cmd, args[0], "/endpoints", "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				if len(v.Endpoints) == 0 {
					fmt.Fprintln(w, "  No endpoint.")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "COMPONENT\tSERVICE\tHOST\tPORT\tPROTOCOL\tREACH")
				for _, e := range v.Endpoints {
					reach := "outside"
					if e.Inner {
						reach = "cluster only"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", orDash(e.Component), orDash(e.Service), orDash(e.Host), e.Port, orDash(e.Protocol), reach)
				}
				tw.Flush()
			})
		},
	}.build()
}

func pageFlags(cmd *cobra.Command, page, size *int, defaultSize int) {
	cmd.Flags().IntVar(page, "page", 1, "page, from 1")
	cmd.Flags().IntVar(size, "page-size", defaultSize, "entries per page, 100 at most")
}

func newAppRevisionsCommand(d Deps) *cobra.Command {
	var page, size int
	return appCommand{
		use:   "revisions <kind>/<name>",
		short: "List the revisions of the application in the environment",
		long: `Lists the revisions of the application in the environment, newest first, with their status as
the console colours it (complete green, running blue, failed red, terminated gray), who
deployed them and when.
Prints:   one line per revision, then the total.`,
		example: `  rmia app revisions service/integration-engine
  rmia app revisions link/erp --page 2 --page-size 10`,
		args: 1,
		bind: func(cmd *cobra.Command) { pageFlags(cmd, &page, &size, 20) },
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Total     int `json:"total"`
				Revisions []struct {
					reading
					Version, DeployedBy, Created, Reason string
				} `json:"revisions"`
			}
			query := fmt.Sprintf("?page=%d&pageSize=%d", page, size)
			return appRead(d, s, out, cmd, args[0], "/revisions", query, &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				tw := table(w)
				fmt.Fprintln(tw, "REVISION\tSTATUS\tDEPLOYED BY\tDATE\tREASON")
				for _, r := range v.Revisions {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Version, mark(w, r.Signal, r.Label), orDash(r.DeployedBy), orDash(r.Created), orDash(r.Reason))
				}
				tw.Flush()
				fmt.Fprintf(w, "%d revisions in all\n", v.Total)
			})
		},
	}.build()
}

func printSteps(w io.Writer, steps []appStep, indent string) {
	for _, step := range steps {
		fmt.Fprintf(w, "%s%s %s (%s)", indent, mark(w, step.Signal, step.Label), step.Name, orDash(step.Type))
		if step.Message != "" {
			fmt.Fprintf(w, ": %s", step.Message)
		}
		fmt.Fprintln(w)
		printSteps(w, step.Steps, indent+"  ")
	}
}

func newAppWorkflowCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "workflow <kind>/<name>",
		short: "Show the run of the workflow under way, or the last one, step by step",
		long: `Shows the run of the workflow of the application under way in the environment, or the last one,
each step with its phase and message, and lists the workflows the application has. rmia app
deployments lists the runs before it.
Prints:   the run and its steps, then the workflows.`,
		example: `  rmia app workflow service/event-streams`,
		args:    1,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Run *struct {
					reading
					Revision, Mode, Started, Ended string
					Steps                          []appStep `json:"steps"`
				} `json:"run"`
				Workflows []struct {
					Name, Environment, Component string
					Default                      bool
					Steps                        []string
				} `json:"workflows"`
			}
			return appRead(d, s, out, cmd, args[0], "/workflow", "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				if v.Run == nil {
					fmt.Fprintln(w, "  No run of the workflow in this environment yet.")
				} else {
					fmt.Fprintf(w, "Run of %s   %s\n", orDash(v.Run.Revision), mark(w, v.Run.Signal, v.Run.Label))
					fmt.Fprintf(w, "  started %s, ended %s, mode %s\n", orDash(v.Run.Started), orDash(v.Run.Ended), orDash(v.Run.Mode))
					printSteps(w, v.Run.Steps, "  ")
				}
				if len(v.Workflows) == 0 {
					return
				}
				fmt.Fprintln(w, "\nWorkflows:")
				for _, wf := range v.Workflows {
					scope := orElseText(wf.Component, "whole application")
					fmt.Fprintf(w, "  %s (environment %s, %s): %s\n", wf.Name, orDash(wf.Environment), scope, strings.Join(wf.Steps, ", "))
				}
			})
		},
	}.build()
}

func newAppDeploymentsCommand(d Deps) *cobra.Command {
	var page, size int
	return appCommand{
		use:   "deployments <kind>/<name>",
		short: "List the deployments the workflow ran in the environment",
		long: `Lists the runs of the workflow of the application in the environment, newest first, with their
status (succeeded green, failed red, running blue), the revision they deployed and when.
rmia app deployment shows one step by step.
Prints:   one line per deployment, then the total.`,
		example: `  rmia app deployments policy/web
  rmia app deployments service/logging --page-size 3 -o json`,
		args: 1,
		bind: func(cmd *cobra.Command) { pageFlags(cmd, &page, &size, 10) },
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Total       int `json:"total"`
				Deployments []struct {
					reading
					Name, Workflow, Revision, Message, Started, Ended string
				} `json:"deployments"`
			}
			query := fmt.Sprintf("?page=%d&pageSize=%d", page, size)
			return appRead(d, s, out, cmd, args[0], "/deployments", query, &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				tw := table(w)
				fmt.Fprintln(tw, "DEPLOYMENT\tSTATUS\tREVISION\tWORKFLOW\tSTARTED\tENDED\tMESSAGE")
				for _, r := range v.Deployments {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, mark(w, r.Signal, r.Label), orDash(r.Revision), orDash(r.Workflow), orDash(r.Started), orDash(r.Ended), orDash(r.Message))
				}
				tw.Flush()
				fmt.Fprintf(w, "%d deployments in all\n", v.Total)
			})
		},
	}.build()
}

func newAppDeploymentCommand(d Deps) *cobra.Command {
	return appCommand{
		use:   "deployment <kind>/<name> <deployment>",
		short: "Show one deployment step by step",
		long: `Shows one run of the workflow, as rmia app deployments names it: its status, the revision it
deployed, and each step with its phase and, when it failed, its message.
Prints:   the deployment and its steps.`,
		example: `  rmia app deployment service/logging <deployment>`,
		args:    2,
		run: func(cmd *cobra.Command, args []string, s *scope, out *outputFlag) error {
			var v struct {
				appWhere
				Deployment struct {
					reading
					Name, Workflow, Revision, Message, Started, Ended string
					Steps                                             []appStep `json:"steps"`
				} `json:"deployment"`
			}
			return appRead(d, s, out, cmd, args[0], "/deployments/"+url.PathEscape(args[1]), "", &v, func(w io.Writer) {
				printWhere(w, v.appWhere)
				r := v.Deployment
				fmt.Fprintf(w, "Deployment %s   %s\n", r.Name, mark(w, r.Signal, r.Label))
				fmt.Fprintf(w, "  revision %s, workflow %s, started %s, ended %s\n", orDash(r.Revision), orDash(r.Workflow), orDash(r.Started), orDash(r.Ended))
				if r.Message != "" {
					fmt.Fprintf(w, "  %s\n", r.Message)
				}
				printSteps(w, r.Steps, "  ")
			})
		},
	}.build()
}
