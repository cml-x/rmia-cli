package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/config"
)

// clusterEntry is a cluster as the API lists it to a business unit.
type clusterEntry struct {
	Name        string            `json:"name"`
	Alias       string            `json:"alias,omitempty"`
	Description string            `json:"description,omitempty"`
	Status      string            `json:"status,omitempty"`
	Reason      string            `json:"reason,omitempty"`
	Connection  string            `json:"connection,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// clusterMark is the state the console shows for a cluster: green when Healthy, red when the
// tunnel of a cluster that joined by itself is closed, gray otherwise, with the status as the
// platform gives it.
func clusterMark(c clusterEntry) (signal, label string) {
	label = config.FirstOf(c.Status, "Unknown")
	switch c.Status {
	case "Healthy":
		return "green", label
	case "Unreachable":
		return "red", label
	}
	return "gray", label
}

func listClusters(ctx context.Context, t target) ([]clusterEntry, error) {
	var answer struct {
		Clusters []clusterEntry `json:"clusters"`
	}
	if err := t.call(ctx, http.MethodGet, "/cloud/v1/clusters?page=0&pageSize=100", nil, &answer); err != nil {
		return nil, err
	}
	return answer.Clusters, nil
}

func getCluster(ctx context.Context, t target, name string) (clusterEntry, error) {
	var c clusterEntry
	err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/clusters/%s", name), nil, &c)
	return c, err
}

func newClusterCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cluster",
		Short: "List, register and delete the clusters a business unit can place targets on, and add them to addons",
		Long: `The clusters a business unit can use: its own, those of its organization, and those shared by
the platform. Register one with rmia cluster create, which also installs what environments need on
it: rmia cluster status follows it, rmia cluster upgrade does it again. Remove one with rmia
cluster delete, add it to an addon of the platform, such as otel, with rmia cluster enable.`,
		Example: `  rmia cluster list
  rmia cluster create --name paris-1 --kubeconfig ~/.rmia/clusters/203.0.113.10.yaml
  rmia cluster status paris-1
  rmia cluster enable otel --cluster paris-1
  rmia cluster delete paris-1 --yes`,
	}
	var s scope
	var out outputFlag
	list := &cobra.Command{
		Use:   "list",
		Short: "List the clusters available to the business unit, with their state",
		Long: `Lists the clusters the business unit can place a target on, as the target dialog of the console
does: alias, region, connection and state (green when Healthy). The connection is direct when the
platform reaches the cluster (rmia cluster create), tunnel when the cluster reaches the platform
(rmia cluster join). A target can only be created on a healthy cluster.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   name, alias, region, connection and state of each cluster; with -o json, the list of the platform.`,
		Example: `  rmia cluster list
  rmia cluster list -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			clusters, err := listClusters(cmd.Context(), t)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, clusters, func() {
				if len(clusters) == 0 {
					fmt.Fprintln(w, "No cluster available. Register one with: rmia cluster create")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tALIAS\tREGION\tCONNECTION\tSTATE")
				for _, c := range clusters {
					signal, label := clusterMark(c)
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.Name, orDash(c.Alias), orDash(c.Labels["region"]), orDash(c.Connection), mark(w, signal, label))
				}
				tw.Flush()
			})
		},
	}
	s.bindBusinessUnit(list)
	out.bind(list)
	cmd.AddCommand(list, newClusterCreateCommand(d), newClusterJoinCommand(d), newClusterDeleteCommand(d), newClusterStatusCommand(d), newClusterUpgradeCommand(d), newClusterAddonCommand(d, true), newClusterAddonCommand(d, false))
	return cmd
}

// targetEntry is a target as the API lists it.
type targetEntry struct {
	Name        string `json:"name"`
	Alias       string `json:"alias,omitempty"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	Cluster     struct {
		ClusterName string `json:"clusterName"`
		Namespace   string `json:"namespace"`
	} `json:"cluster"`
}

// listTargets gives the targets the console lists: those the platform made itself are left out.
func listTargets(ctx context.Context, t target) ([]targetEntry, error) {
	var answer struct {
		Targets []targetEntry `json:"targets"`
	}
	if err := t.call(ctx, http.MethodGet, "/cloud/v1/targets", nil, &answer); err != nil {
		return nil, err
	}
	shown := answer.Targets[:0]
	for _, target := range answer.Targets {
		if target.Type != "cloud" {
			shown = append(shown, target)
		}
	}
	return shown, nil
}

func findTarget(ctx context.Context, t target, wanted string) (targetEntry, error) {
	targets, err := listTargets(ctx, t)
	if err != nil {
		return targetEntry{}, err
	}
	var byAlias []targetEntry
	for _, target := range targets {
		if target.Name == wanted {
			return target, nil
		}
		if strings.EqualFold(target.Alias, wanted) {
			byAlias = append(byAlias, target)
		}
	}
	switch len(byAlias) {
	case 1:
		return byAlias[0], nil
	case 0:
		names := make([]string, len(targets))
		for i, target := range targets {
			names[i] = fmt.Sprintf("%s (%s)", config.FirstOf(target.Alias, target.Name), target.Name)
		}
		if len(names) == 0 {
			return targetEntry{}, fmt.Errorf("no target %q: the business unit has none yet (rmia target create)", wanted)
		}
		return targetEntry{}, fmt.Errorf("no target %q in the business unit; there are: %s", wanted, strings.Join(names, ", "))
	default:
		return targetEntry{}, fmt.Errorf("several targets have the alias %q: give its name", wanted)
	}
}

func newTargetCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "target",
		Short: "List, create and delete the targets of a business unit",
		Long: `A target is a namespace of a cluster, given to the business unit: environments are placed on
targets. These commands do what the Targets page of the console does.`,
		Example: `  rmia target list
  rmia target create --cluster paris-1 --alias paris-prod
  rmia target delete paris-prod --yes`,
	}
	cmd.AddCommand(newTargetListCommand(d), newTargetCreateCommand(d), newTargetDeleteCommand(d))
	return cmd
}

func newTargetListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var clusterName string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the targets of the business unit, with the state of their cluster",
		Long: `Lists the targets of the business unit as the console does, with the state of the cluster each
is on (green when Healthy). --cluster keeps the targets of one cluster.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   name, alias, type, cluster, namespace and state of each target; with -o json, the list.`,
		Example: `  rmia target list
  rmia target list --cluster paris-1 -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			targets, err := listTargets(cmd.Context(), t)
			if err != nil {
				return err
			}
			if clusterName != "" {
				kept := targets[:0]
				for _, target := range targets {
					if target.Cluster.ClusterName == clusterName {
						kept = append(kept, target)
					}
				}
				targets = kept
			}
			clusters := map[string]clusterEntry{}
			for _, target := range targets {
				name := target.Cluster.ClusterName
				if _, read := clusters[name]; read || name == "" {
					continue
				}
				c, err := getCluster(cmd.Context(), t, name)
				if err != nil {
					c = clusterEntry{Name: name}
				}
				clusters[name] = c
			}
			sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })
			w := cmd.OutOrStdout()
			return out.print(w, targets, func() {
				if len(targets) == 0 {
					fmt.Fprintln(w, "No target. Create one with: rmia target create --cluster <cluster> --alias <alias>")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tALIAS\tTYPE\tCLUSTER\tNAMESPACE\tCLUSTER STATE")
				for _, target := range targets {
					signal, label := clusterMark(clusters[target.Cluster.ClusterName])
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", target.Name, orDash(target.Alias), typeLabel(target.Type),
						target.Cluster.ClusterName, target.Cluster.Namespace, mark(w, signal, label))
				}
				tw.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&clusterName, "cluster", "", "keep the targets of this cluster")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newTargetCreateCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var clusterName, alias, description string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a target on a healthy cluster",
		Long: `Creates a target on a cluster, as the dialog of the console does: the platform gives it a name
and a namespace of the same value, and lets the secret service of the business unit read
there. The cluster must be healthy (rmia cluster list).

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the target in the platform, and its namespace on the cluster.
Prints:   the name and namespace the platform gave the target.
Again:    creates another target: an alias is not unique.
Next:     rmia env create --alias <alias> --target <name>.`,
		Example: `  rmia target create --cluster paris-1 --alias paris-prod
  rmia target create --cluster paris-1 --alias paris-dev --description "Tests of the payments team"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(alias) == "" {
				return errors.New("alias is required")
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			c, err := getCluster(cmd.Context(), t, clusterName)
			if err != nil {
				return err
			}
			if c.Status != "Healthy" {
				return fmt.Errorf("cannot use an unhealthy cluster: %s is %s", clusterName, config.FirstOf(c.Status, "Unknown"))
			}
			body := map[string]any{
				"alias":   strings.TrimSpace(alias),
				"cluster": map[string]string{"clusterName": clusterName, "namespace": ""},
			}
			if strings.TrimSpace(description) != "" {
				body["description"] = strings.TrimSpace(description)
			}
			var created targetEntry
			if err := t.call(cmd.Context(), http.MethodPost, "/cloud/v1/targets", body, &created); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, created, func() {
				fmt.Fprintf(w, "Target %s created on %s, as %s (namespace %s)\n", alias, clusterName, created.Name, created.Cluster.Namespace)
				fmt.Fprintf(w, "Place an environment on it with: rmia env create --alias <alias> --target %s\n", created.Name)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&clusterName, "cluster", "", "cluster of the target, by its name (rmia cluster list)")
	fl.StringVar(&alias, "alias", "", "name shown in the console")
	fl.StringVar(&description, "description", "", "what the target is for")
	requireFlags(cmd, "cluster", "alias")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newTargetDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <target>",
		Short: "Delete a target no environment uses",
		Long: `Deletes a target, by its name or its alias. As in the console, a target still used by an
environment cannot be deleted: delete the environment first (rmia env delete).
--yes stands for the confirmation.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   removes the target from the platform.
Prints:   that the target is deleted, or why the platform refused.
Again:    a target already deleted is not found.`,
		Example: `  rmia target delete paris-dev --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the target " + args[0])
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			found, err := findTarget(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/targets/%s", found.Name), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Target %s (%s) deleted\n", config.FirstOf(found.Alias, found.Name), found.Name)
			return nil
		},
	}
	s.bindBusinessUnit(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(cmd, "yes")
	return cmd
}
