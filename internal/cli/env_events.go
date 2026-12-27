package cli

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type envEvent struct {
	Time     string `json:"time"`
	Signal   string `json:"signal"`
	Object   string `json:"object"`
	Instance string `json:"instance"`
	Reason   string `json:"reason"`
	Message  string `json:"message"`
	Count    int    `json:"count"`
}

func eventOf(object, instance string, e podEvent) envEvent {
	event := envEvent{
		Time: orDefault(e.LastTimestamp, orDefault(e.EventTime, e.FirstTimestamp)), Signal: "green",
		Object: object, Instance: instance, Reason: e.Reason, Message: cut(masked(e.Message), 500), Count: max(e.Count, 1),
	}
	if e.Type != "Normal" {
		event.Signal = "orange"
	}
	// Neither names the servers, which can be shared with others.
	switch e.Reason {
	case "FailedScheduling":
		event.Message = noCapacity(e.Message)
	case "Scheduled":
		event.Message = "Placed on a server"
	}
	return event
}

// stopsOf tells how the containers of an instance that restarted stopped the last time: no event
// says it.
func stopsOf(object, instance string, pod podObject) []envEvent {
	var events []envEvent
	for _, c := range pod.containers() {
		stopped := c.LastState.Terminated
		if stopped == nil || c.RestartCount == 0 {
			continue
		}
		event := envEvent{
			Time: stopped.FinishedAt, Signal: "red", Object: object, Instance: instance, Reason: orDefault(stopped.Reason, "Stopped"),
			Message: fmt.Sprintf("%s stopped with the exit code %d, then was started again", c.Name, stopped.ExitCode), Count: c.RestartCount,
		}
		if stopped.Reason == "OOMKilled" {
			event.Message = c.Name + " used more memory than its limit: it was stopped, then started again"
		}
		if stopped.ExitCode == 0 {
			event.Signal = "orange"
		}
		events = append(events, event)
	}
	return events
}

// readEvents gives the events of the objects between two times, the latest first.
func readEvents(ctx context.Context, t target, objects []envObject, from, to time.Time) ([]envEvent, []string) {
	instances, notes := instancesOf(ctx, t, objects)
	builds, more := buildsUnderWay(ctx, t, objects)
	notes = append(notes, more...)
	for _, b := range builds {
		if b.pod == "" {
			continue
		}
		builder := envInstance{kind: "build", object: b.Integration, name: b.pod, namespace: b.namespace, cluster: b.cluster}
		var err error
		if builder.podDetail, err = t.podDetail(ctx, b.namespace, b.pod, b.cluster); err != nil {
			notes = append(notes, fmt.Sprintf("The events of the build of %s could not be read: %v", b.Integration, err))
			continue
		}
		instances = append(instances, builder)
	}
	read := make([][]envEvent, len(instances))
	each(instances, func(i int, instance envInstance) {
		object := instance.kind + "/" + instance.object
		for _, e := range instance.Events {
			read[i] = append(read[i], eventOf(object, instance.name, e))
		}
		if instance.restarts() > 0 {
			var pod podObject
			if found, err := t.clusterObject(ctx, instance.namespace, instance.cluster, "Pod", "v1", instance.name, &pod); err == nil && found {
				read[i] = append(read[i], stopsOf(object, instance.name, pod)...)
			}
		}
	})
	events := []envEvent{}
	for _, event := range slices.Concat(read...) {
		at, err := time.Parse(time.RFC3339, event.Time)
		if err != nil || at.Before(from) || at.After(to) {
			continue
		}
		event.Time = atMillis(at.UnixMilli())
		events = append(events, event)
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Time > events[j].Time })
	return events, notes
}

func newEnvEventsCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var resource string
	var warnings bool
	var page, size int
	p := period{usual: time.Hour}
	cmd := &cobra.Command{
		Use:   "events",
		Short: "List what happened lately to what runs in the environment",
		Long: `Lists the events of the instances of the environment, the latest first: started, stopped and
started again, out of memory, waiting for capacity, image not found, probe failed. They cover the
integrations, the API gateways, the auth gateways, the AI gateways, the messaging clusters, the
services of the environment and the builds under way.

The cluster keeps an event for about an hour, whatever --since asks. How a container stopped the
last time is kept as long as its instance: a longer --since finds it.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per event.
Next:     rmia integration health <name>, for one integration; rmia build queue, for the builds.`,
		Example: "  rmia env events\n  rmia env events --warnings\n  rmia env events --resource orders --since 6h",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkPage(page, size); err != nil {
				return err
			}
			from, to, err := p.window()
			if err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			objects, notes, err := everyObject(cmd.Context(), t)
			if err != nil {
				return err
			}
			if resource != "" {
				objects = slices.DeleteFunc(objects, func(o envObject) bool {
					return !strings.EqualFold(o.name, resource) && o.app != resource && !contains(o.integrations, resource)
				})
				if len(objects) == 0 {
					return fmt.Errorf("nothing named %q is deployed in %s: rmia env usage lists what runs", resource, t.env)
				}
			}
			events, more := readEvents(cmd.Context(), t, objects, from, to)
			if warnings {
				events = slices.DeleteFunc(events, func(e envEvent) bool { return e.Signal == "green" })
			}
			answer := struct {
				Environment string     `json:"environment"`
				Since       string     `json:"since"`
				Until       string     `json:"until"`
				Total       int        `json:"total"`
				Events      []envEvent `json:"events"`
				Notes       []string   `json:"notes,omitempty"`
			}{t.env, atMillis(from.UnixMilli()), atMillis(to.UnixMilli()), len(events), pageOf(events, page, size), append(notes, more...)}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				if len(events) == 0 {
					fmt.Fprintf(w, "No event in %s over the period\n", t.env)
				} else {
					tw := table(w)
					fmt.Fprintln(tw, "TIME\tOBJECT\tREASON\tCOUNT\tMESSAGE")
					for _, e := range answer.Events {
						fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", e.Time, e.Object, mark(w, e.Signal, e.Reason), e.Count, strings.ReplaceAll(e.Message, "\n", " "))
					}
					tw.Flush()
					if len(events) > len(answer.Events) {
						fmt.Fprintf(w, "%d events in all: --page gives the others\n", len(events))
					}
				}
				printNotes(w, answer.Notes)
			})
		},
	}
	s.bindEnv(cmd)
	p.bind(cmd)
	cmd.Flags().StringVar(&resource, "resource", "", "keep the events of one object or service, by its name")
	cmd.Flags().BoolVar(&warnings, "warnings", false, "keep the events that tell a problem")
	pageFlags(cmd, &page, &size, 50)
	out.bind(cmd)
	return cmd
}
