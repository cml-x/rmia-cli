package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/spf13/cobra"
)

type policyEntry struct {
	Name              string `json:"name"`
	Application       string `json:"application"`
	SharedApplication bool   `json:"sharedApplication,omitempty"`
}

type policyStatus struct {
	policyEntry
	Rules             map[string]bool `json:"rules"`
	Phase             string          `json:"phase,omitempty"`
	DeploymentStarted string          `json:"deploymentStarted,omitempty"`
	State             string          `json:"state"`
	Label             string          `json:"label"`
	Tone              string          `json:"tone,omitempty"`
	Signal            string          `json:"signal"`
	Reason            string          `json:"reason,omitempty"`
}

func readPolicy(ctx context.Context, t target, name string) (policyStatus, error) {
	var status policyStatus
	err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/policies/%s/status", t.env, name), nil, &status)
	return status, err
}

func printPolicy(cmd *cobra.Command, policy policyStatus) {
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "Policy %s   %s\n", policy.Name, mark(w, policy.Signal, policy.Label))
	fmt.Fprintf(w, "  application    %s\n", policy.Application)
	fmt.Fprintf(w, "  ingress rules  %s\n", yesNo(policy.Rules["ingress"]))
	fmt.Fprintf(w, "  egress rules   %s\n", yesNo(policy.Rules["egress"]))
	if policy.Reason != "" {
		fmt.Fprintf(w, "  reason         %s\n", policy.Reason)
	}
}

func yesNo(value bool) string {
	if value {
		return "set"
	}
	return "none"
}

func newPolicyCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Create, apply, follow and delete the network policies of an environment",
		Long: `A network policy says what may reach the integrations of an environment (ingress) and what they
may reach (egress). Each policy lives in an application of its own, <environment>-policy-<name>,
and is deployed alone. These commands do what the Network policies page of the console does.`,
		Example: `  rmia policy create web
  rmia policy rules web ingress --file ingress.json
  rmia policy apply web --wait 2m
  rmia policy status web`,
	}
	cmd.AddCommand(
		newPolicyListCommand(d), newPolicyCreateCommand(d), newPolicyRulesCommand(d), newPolicyStatusCommand(d),
		newPolicyApplyCommand(d), newPolicyRecycleCommand(d), newPolicyDeleteCommand(d),
	)
	return cmd
}

func newPolicyListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the network policies of the environment",
		Long: `Lists the network policies of the environment with the application each lives in. The state of
each is given by rmia policy status, or by rmia env status for all.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per policy; with -o json, what the platform answered.`,
		Example: `  rmia policy list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Policies []policyEntry `json:"policies"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/policies", t.env), nil, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer.Policies, func() {
				if len(answer.Policies) == 0 {
					fmt.Fprintln(w, "No network policy. Create one with: rmia policy create <name>")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tAPPLICATION")
				for _, policy := range answer.Policies {
					fmt.Fprintf(tw, "%s\t%s\n", policy.Name, policy.Application)
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newPolicyCreateCommand(d Deps) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a network policy, with no rule yet",
		Long: `Creates a network policy, with no rule yet, as the console's panel does: a name of at most 40
lowercase letters, digits and dashes, starting with a letter, not ending with a dash, not used
in the environment. Nothing is deployed until it is applied.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   the policy in the platform.
Prints:   the application of the policy.
Again:    refused: the name is taken.
Next:     rmia policy rules <name> ingress|egress --file <rules.json>, then rmia policy apply <name>.`,
		Example: `  rmia policy create web`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Application string `json:"application"`
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/policies", t.env), map[string]any{"name": args[0]}, &answer); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Policy %s created (application %s). Give it rules with: rmia policy rules %s ingress --file <rules.json>\n", args[0], answer.Application, args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}

func newPolicyRulesCommand(d Deps) *cobra.Command {
	var s scope
	var settings settingsFlags
	cmd := &cobra.Command{
		Use:   "rules <name> <ingress|egress>",
		Short: "Write the rules of a network policy in one direction",
		Long: `Writes the incoming (ingress) or outgoing (egress) rules of a policy, as the Ingress and Egress
tabs of the console: the settings of the definition np-ingress-rules or np-egress-rules,
replaced as a whole. The change takes effect once the policy is applied.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   the rules of the policy in the platform.
Prints:   that the rules are written.
Again:    safe; the last rules written hold.
Next:     rmia policy apply <name>.`,
		Example: `  rmia policy rules web ingress --file ingress.json
  rmia policy rules web egress --file egress.json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[1] != "ingress" && args[1] != "egress" {
				return errors.New("the direction is ingress or egress")
			}
			if !settings.given() {
				return errors.New("give the rules with --file or --set")
			}
			props, err := settings.read()
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			path := t.path("/cloud/v1/environments/%s/policies/%s/rules/%s", t.env, args[0], args[1])
			if err := t.call(cmd.Context(), http.MethodPut, path, map[string]any{"properties": props}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "The %s rules of %s are written. Apply them with: rmia policy apply %s\n", args[1], args[0], args[0])
			return nil
		},
	}
	settings.bind(cmd, "rules")
	s.bindEnv(cmd)
	return cmd
}

func newPolicyStatusCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "status <name>",
		Short: "Show where a network policy stands, as its page in the console",
		Long: `Shows the state of a policy with the labels and colors of the console: green Ready once
deployed, orange Not ready (Not deployed yet), red Failed with the reason, gray Deploying. A
policy only configures the network: nothing runs that would report on itself.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   the state, and which directions have rules; with -o json, what the platform answered.`,
		Example: `  rmia policy status web`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			policy, err := readPolicy(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			return out.print(cmd.OutOrStdout(), policy, func() { printPolicy(cmd, policy) })
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newPolicyApplyCommand(d Deps) *cobra.Command {
	var s scope
	wait := waitFlag{most: d.MaxWait}
	cmd := &cobra.Command{
		Use:   "apply <name>",
		Short: "Deploy a network policy with the workflow of the environment",
		Long: `Deploys the policy with the workflow of the environment, triggered as from the console. With
--wait, follows it every 10 seconds until it settles, then prints its state.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   starts a deployment.
Prints:   that it started; with --wait, the state it settled in.
Again:    safe; deploys again what is written.`,
		Example: `  rmia policy apply web --wait 2m`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var former policyStatus
			if wait.timeout > 0 {
				if former, err = readPolicy(cmd.Context(), t, args[0]); err != nil {
					return err
				}
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/policies/%s/apply", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deployment of the policy %s started\n", args[0])
			var last policyStatus
			if err := wait.until(cmd.Context(), func(ctx context.Context) (bool, error) {
				policy, err := readPolicy(ctx, t, args[0])
				last = policy
				return err == nil && newDeployment(former.DeploymentStarted, policy.DeploymentStarted) && settled(policy.State), err
			}); err != nil {
				return err
			}
			if wait.timeout > 0 {
				printPolicy(cmd, last)
			}
			return nil
		},
	}
	wait.bind(cmd)
	s.bindEnv(cmd)
	return cmd
}

func newPolicyRecycleCommand(d Deps) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "recycle <name>",
		Short: "Take a network policy down, keeping it",
		Long: `Takes down what the policy deployed and keeps it: applying it again brings it back. Refused for
a policy still deployed with other parts of the environment.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   undeploys the policy.
Prints:   that it is being taken down.
Again:    safe.`,
		Example: `  rmia policy recycle web`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/policies/%s/recycle", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "The policy %s is being taken down; follow it with: rmia policy status %s\n", args[0], args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}

func newPolicyDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a network policy",
		Long: `Deletes a policy as the console does: taken down, then removed with its application; one still
deployed with other parts is taken out of their application, and the rest is deployed again.
--yes stands for the confirmation.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   removes the policy and what it deployed.
Prints:   that the policy is deleted.
Again:    a policy already deleted is not found.`,
		Example: `  rmia policy delete web --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the network policy " + args[0])
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/environments/%s/policies/%s", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Policy %s deleted\n", args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(cmd, "yes")
	return cmd
}
