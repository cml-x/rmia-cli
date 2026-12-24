package cli

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
)

// serviceKeys are the services an environment can have, by the key of the console.
var serviceKeys = []string{"integration-engine", "event-streams", "logging", "secret-service"}

type serviceEntry struct {
	Service           string `json:"service"`
	Name              string `json:"name"`
	Configured        bool   `json:"configured"`
	Application       string `json:"application,omitempty"`
	Component         string `json:"component,omitempty"`
	SharedApplication bool   `json:"sharedApplication,omitempty"`
	Phase             string `json:"phase,omitempty"`
	DeploymentStarted string `json:"deploymentStarted,omitempty"`
	State             string `json:"state"`
	Label             string `json:"label"`
	Tone              string `json:"tone,omitempty"`
	Signal            string `json:"signal"`
	Reason            string `json:"reason,omitempty"`
}

type servicesAnswer struct {
	Environment string         `json:"environment"`
	State       string         `json:"state"`
	Label       string         `json:"label"`
	Signal      string         `json:"signal"`
	Reason      string         `json:"reason,omitempty"`
	Services    []serviceEntry `json:"services"`
}

// settled tells whether a state no longer moves: anything but a deployment under way.
func settled(state string) bool { return state != "deploying" }

func serviceArg(args []string) (string, error) {
	if contains(serviceKeys, args[0]) {
		return args[0], nil
	}
	return "", fmt.Errorf("no service %q: the services are %s", args[0], strings.Join(serviceKeys, ", "))
}

func readService(ctx context.Context, t target, key string) (serviceEntry, error) {
	var entry serviceEntry
	err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/services/%s", t.env, key), nil, &entry)
	return entry, err
}

func printService(cmd *cobra.Command, entry serviceEntry) {
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "%s   %s\n", entry.Name, mark(w, entry.Signal, entry.Label))
	if !entry.Configured {
		fmt.Fprintf(w, "  Not activated. Activate it with: rmia service activate %s\n", entry.Service)
		return
	}
	fmt.Fprintf(w, "  application  %s\n", entry.Application)
	fmt.Fprintf(w, "  component    %s\n", entry.Component)
	fmt.Fprintf(w, "  phase        %s\n", orDash(entry.Phase))
	if entry.Reason != "" {
		fmt.Fprintf(w, "  reason       %s\n", entry.Reason)
	}
	if entry.SharedApplication {
		fmt.Fprintln(w, "  It still lives in the application named after the environment, from before each service had its own.")
	}
}

const servicesList = "integration-engine (RMIA Integration Engine), event-streams (RMIA Event Streams), logging (Log Exporter), secret-service (Secret Service)"

func newServiceCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "Activate, apply, follow, recycle and delete the services of an environment",
		Long: `The services of an environment, as its pages in the console: ` + servicesList + `.

Each service lives in an application of its own, <environment>-<suffix>, bound to the
environment. Activating writes it; applying deploys it with the workflow of the environment.
The applications of the other pages (integrations, Event Streams clusters, secrets) need their
service activated and applied first.`,
		Example: `  rmia service list
  rmia service activate integration-engine
  rmia service apply integration-engine --wait 10m
  rmia service status integration-engine`,
	}
	cmd.AddCommand(
		newServiceListCommand(d), newServiceStatusCommand(d), newServiceActivateCommand(d), newServiceSetCommand(d),
		newServiceApplyCommand(d), newServiceRecycleCommand(d), newServiceDeleteCommand(d),
	)
	return cmd
}

func newServiceListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the services of the environment and where each stands",
		Long: `Lists every service the environment can have, activated or not, with the state the console
shows: green Ready, orange Not ready, red Failed, gray Deploying or Not activated, and the
reason when it is not ready. The state of the environment as a whole comes first.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per service; with -o json, what the platform answered.`,
		Example: `  rmia service list
  rmia service list --env production -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer servicesAnswer
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/services", t.env), nil, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				fmt.Fprintf(w, "Environment %s   %s\n\n", t.env, mark(w, answer.Signal, answer.Label))
				tw := table(w)
				fmt.Fprintln(tw, "SERVICE\tKEY\tSTATE\tAPPLICATION\tREASON")
				for _, entry := range answer.Services {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", entry.Name, entry.Service, mark(w, entry.Signal, entry.Label), orDash(entry.Application), orDash(entry.Reason))
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newServiceStatusCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "status <service>",
		Short: "Show where a service stands, as its page in the console",
		Long: `Shows the state of one service: ` + servicesList + `. Green Ready, orange Not ready,
red Failed, gray Deploying or Not activated; the reason is given when it is not ready, such as
the message of a failed step of the deployment.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   the state, the application, the component and the phase of the deployment.`,
		Example: `  rmia service status logging
  rmia service status event-streams -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := serviceArg(args)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			entry, err := readService(cmd.Context(), t, key)
			if err != nil {
				return err
			}
			return out.print(cmd.OutOrStdout(), entry, func() { printService(cmd, entry) })
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newServiceActivateCommand(d Deps) *cobra.Command {
	var s scope
	var settings settingsFlags
	cmd := &cobra.Command{
		Use:   "activate <service>",
		Short: "Activate a service in the environment",
		Long: `Activates a service in the environment, as its page in the console does: ` + servicesList + `.
The service is written in an application of its own, with the settings given; with none, the
platform's defaults apply, as when the console activates it. Nothing is deployed until it is
applied.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   the service in the platform.
Prints:   the application of the service, or that it was already activated.
Again:    safe; a service already activated is left as it is (change it with rmia service set).
Next:     rmia service apply <service> --wait 10m.`,
		Example: `  rmia service activate integration-engine
  rmia service activate logging --file logging.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := serviceArg(args)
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
				Application string `json:"application"`
				Created     bool   `json:"created"`
			}
			body := map[string]any{"properties": props}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/services/%s", t.env, key), body, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if answer.Created {
				fmt.Fprintf(w, "%s activated in %s (application %s). Deploy it with: rmia service apply %s\n", key, t.env, answer.Application, key)
			} else {
				fmt.Fprintf(w, "%s was already activated in %s (application %s); nothing changed\n", key, t.env, answer.Application)
			}
			return nil
		},
	}
	settings.bind(cmd, "settings of the service")
	s.bindEnv(cmd)
	return cmd
}

func newServiceSetCommand(d Deps) *cobra.Command {
	var s scope
	var settings settingsFlags
	cmd := &cobra.Command{
		Use:   "set <service>",
		Short: "Change the settings of a service",
		Long: `Merges the settings given into those of an activated service, as saving its form in the
console does. The change takes effect once the service is applied.

Needs:    rmia login; rmia set-bu; rmia set-env or --env; the service activated.
Writes:   the settings of the service in the platform.
Prints:   the settings after the change.
Again:    safe.
Next:     rmia service apply <service>.`,
		Example: `  rmia service set logging --file logging.json
  rmia service set integration-engine --set <key>=<value>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := serviceArg(args)
			if err != nil {
				return err
			}
			if !settings.given() {
				return fmt.Errorf("give the settings with --set or --file")
			}
			props, err := settings.read()
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer map[string]any
			if err := t.call(cmd.Context(), http.MethodPatch, t.path("/cloud/v1/environments/%s/services/%s", t.env, key), map[string]any{"properties": props}, &answer); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Settings of %s changed. Apply them with: rmia service apply %s\n", key, key)
			return nil
		},
	}
	settings.bind(cmd, "settings to merge")
	s.bindEnv(cmd)
	return cmd
}

func newServiceApplyCommand(d Deps) *cobra.Command {
	var s scope
	wait := waitFlag{most: d.MaxWait}
	cmd := &cobra.Command{
		Use:   "apply <service>",
		Short: "Deploy a service with the workflow of the environment",
		Long: `Deploys the application of a service with the workflow of the environment, workflow-<env>,
triggered as from the console (web). With --wait, follows the deployment every 10 seconds, as
the console does, until it settles, then prints the state.

Needs:    rmia login; rmia set-bu; rmia set-env or --env; the service activated.
Writes:   starts a deployment.
Prints:   that it started; with --wait, the state it settled in.
Again:    safe; deploys again what is written.`,
		Example: `  rmia service apply integration-engine
  rmia service apply event-streams --wait 10m`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := serviceArg(args)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var former serviceEntry
			if wait.timeout > 0 {
				if former, err = readService(cmd.Context(), t, key); err != nil {
					return err
				}
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/services/%s/apply", t.env, key), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deployment of %s started\n", key)
			var last serviceEntry
			if err := wait.until(cmd.Context(), func(ctx context.Context) (bool, error) {
				entry, err := readService(ctx, t, key)
				last = entry
				return err == nil && newDeployment(former.DeploymentStarted, entry.DeploymentStarted) && settled(entry.State), err
			}); err != nil {
				return err
			}
			if wait.timeout > 0 {
				printService(cmd, last)
			}
			return nil
		},
	}
	wait.bind(cmd)
	s.bindEnv(cmd)
	return cmd
}

func newServiceRecycleCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "recycle <service>",
		Short: "Take down what a service deployed, keeping its settings",
		Long: `Takes down what the application of a service deployed in the environment, as Recycle in the
console. Its settings stay: applying it again brings it back. Without --yes, nothing is taken
down.

Needs:    rmia login; rmia set-bu; rmia set-env or --env; the service activated.
Writes:   undeploys the service.
Prints:   that it is being taken down.
Again:    safe.
Next:     rmia service apply <service> to bring it back.`,
		Example: `  rmia service recycle event-streams --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := serviceArg(args)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if !yes {
				return fmt.Errorf("nothing is taken down: what %s deployed in %s would stop, and its settings would stay. Confirm with --yes", key, t.env)
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/services/%s/recycle", t.env, key), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s is being taken down; follow it with: rmia service status %s\n", key, key)
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm that what the service deployed is taken down")
	return cmd
}

func newServiceDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <service>",
		Short: "Delete a service of the environment",
		Long: `Deletes a service as the console does: it is taken down, then removed with its application
(the platform waits up to a minute for it to be undeployed). A service still in the
application named after the environment is taken out of it, and the rest is deployed again.
--yes stands for the confirmation.

Needs:    rmia login; rmia set-bu; rmia set-env or --env; the service activated.
Writes:   removes the service and what it deployed.
Prints:   that the service is deleted.
Again:    a service already deleted is not activated: the platform answers so.`,
		Example: `  rmia service delete logging --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the service " + args[0])
			}
			key, err := serviceArg(args)
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/environments/%s/services/%s", t.env, key), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s deleted from %s\n", key, t.env)
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(cmd, "yes")
	return cmd
}
