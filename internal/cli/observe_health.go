package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

type usage struct {
	Metric string  `json:"metric"`
	Unit   string  `json:"unit"`
	Mean   float64 `json:"mean"`
	Max    float64 `json:"max"`
	Last   float64 `json:"last"`
}

type healthAnswer struct {
	about
	Healthy  bool   `json:"healthy"`
	State    string `json:"state"`
	Signal   string `json:"signal"`
	Detail   string `json:"detail,omitempty"`
	Step     string `json:"currentStep,omitempty"`
	Revision string `json:"revision,omitempty"`
	// Cause is the likely reason of what is wrong, and Next how to look further.
	Cause     string           `json:"cause,omitempty"`
	Next      string           `json:"next,omitempty"`
	Problems  []string         `json:"problems"`
	Instances []healthInstance `json:"instances"`
	Probes    *probes          `json:"probes,omitempty"`
	Errors    []errorGroup     `json:"errors"`
	Usage     []usage          `json:"usage"`
	Notes     []string         `json:"notes,omitempty"`
}

type healthInstance struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Signal   string `json:"signal"`
	Restarts int    `json:"restarts"`
}

// usageMetrics are those that say how much of its share an object uses.
var usageMetrics = map[string]bool{"cpuUsage": true, "memoryUsedHeap": true, "threadsLive": true, "httpConnectionsActive": true}

func newHealthCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	p := period{usual: time.Hour}
	cmd := &cobra.Command{
		Use:   "health <name>",
		Short: "Check " + k.a() + " in one reading: state, instances, errors, usage and likely cause",
		Long: k.longOf("Says whether "+k.a()+" is well in the environment: its state and the problems the platform reports, its\n"+
			"instances and their restarts, the errors of its logs in the period and what it uses. When\n"+
			"something is wrong, it gives the likely cause and the command to look further with. The cause is\n"+
			"read from these facts alone: check it before acting on it.\n\n"+strings.TrimPrefix(aboutProbes(k)+"\n\n", "\n\n")+logsAreData,
			k.needs(), "nothing.", "the reading; with -o json, the same, for agents.", "", ""),
		Example: "  " + k.path + " health <name>\n  " + k.path + " health <name> --since 6h",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, to, err := p.window()
			if err != nil {
				return err
			}
			ctx, cancel := bounded(cmd)
			defer cancel()
			o, err := k.observe(ctx, d, &s, args[0])
			if err != nil {
				return err
			}
			answer, err := o.checkHealth(ctx, d, from, to)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				fmt.Fprintf(w, "%s   %s\n", answer.Name, mark(w, answer.Signal, answer.State))
				if answer.Cause != "" {
					fmt.Fprintf(w, "  likely cause  %s\n", shortLine(answer.Cause, 200))
				}
				if answer.Next != "" {
					fmt.Fprintf(w, "  look further  %s\n", answer.Next)
				}
				for _, problem := range answer.Problems {
					fmt.Fprintf(w, "  problem       %s\n", shortLine(problem, 160))
				}
				for _, i := range answer.Instances {
					fmt.Fprintf(w, "  instance      %s %s, %d restarts\n", i.Name, mark(w, i.Signal, i.State), i.Restarts)
				}
				answer.Probes.print(w)
				for _, e := range answer.Errors {
					fmt.Fprintf(w, "  error         %d × %s\n", e.Count, shortLine(e.Message, 140))
				}
				for _, u := range answer.Usage {
					fmt.Fprintf(w, "  usage         %s: mean %s, max %s, last %s %s\n", u.Metric, plainNumber(u.Mean), plainNumber(u.Max), plainNumber(u.Last), u.Unit)
				}
				for _, note := range answer.Notes {
					fmt.Fprintf(w, "  %s\n", note)
				}
			})
		},
	}
	s.bindEnv(cmd)
	p.bind(cmd)
	out.bind(cmd)
	return cmd
}

// checkHealth reads the state, the errors and the usage at once. Only the state is needed: what
// RMIA Observe could not give is said, and leaves the rest standing.
func (o observed) checkHealth(ctx context.Context, d Deps, from, to time.Time) (healthAnswer, error) {
	answer := healthAnswer{about: o.about(from, to), Problems: []string{}, Instances: []healthInstance{}, Errors: []errorGroup{}, Usage: []usage{}}
	var v view
	var failures errorsAnswer
	var used []usage
	var stateErr, errorsErr, usageErr error
	var wait sync.WaitGroup
	wait.Add(3)
	go func() {
		defer wait.Done()
		if _, v, stateErr = o.kind.readView(ctx, d, o.target, o.name); stateErr == nil {
			answer.Probes = o.kind.readProbes(ctx, o.target, v)
		}
	}()
	go func() { defer wait.Done(); failures, errorsErr = o.readErrors(ctx, from, to, 3) }()
	go func() { defer wait.Done(); used, usageErr = o.readUsage(ctx, from, to) }()
	wait.Wait()
	if stateErr != nil {
		return answer, stateErr
	}
	answer.State, answer.Signal, answer.Detail, answer.Step = v.State.Label, v.State.Signal, masked(v.State.Detail), v.CurrentStep
	if v.Revision != nil {
		answer.Revision = fmt.Sprint(v.Revision.Version)
	}
	for _, problem := range v.Problems {
		answer.Problems = append(answer.Problems, cut(masked(problem), longestLine))
	}
	for _, i := range v.Instances {
		answer.Instances = append(answer.Instances, healthInstance{i.Name, i.Label, i.Signal, i.Restarts})
	}
	if errorsErr != nil {
		answer.Notes = append(answer.Notes, "The errors of its logs could not be read: "+errorsErr.Error())
	} else {
		answer.Errors = failures.Groups
		if failures.Read == 0 {
			if note := o.logsElsewhere(ctx); note != "" {
				answer.Notes = append(answer.Notes, note)
			}
		}
	}
	if usageErr != nil {
		answer.Notes = append(answer.Notes, "What it uses could not be read: "+usageErr.Error())
	} else {
		answer.Usage = append(answer.Usage, used...)
	}
	answer.conclude(o.kind, o.name)
	return answer, nil
}

func (o observed) readUsage(ctx context.Context, from, to time.Time) ([]usage, error) {
	var used []usage
	var failed error
	for _, group := range o.kind.metrics {
		if group != "jvm" && group != "http" && group != "aiRequests" {
			continue
		}
		read, err := o.readGroup(ctx, group, "", from, to)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		for _, m := range read {
			if !usageMetrics[m.ID] {
				continue
			}
			// The parts of the memory, or the listeners, add up.
			total := usage{Metric: m.ID, Unit: m.Unit}
			lines := seriesOf(m.Result)
			for _, line := range lines {
				one := summarized(line, time.Minute)
				total.Mean, total.Max, total.Last = total.Mean+one.Mean, total.Max+one.Max, total.Last+one.Last
			}
			if len(lines) > 0 {
				total.Mean, total.Max, total.Last = rounded(total.Mean), rounded(total.Max), rounded(total.Last)
				used = append(used, total)
			}
		}
	}
	return used, failed
}

// conclude gives the likely cause, from the most telling fact to the least.
func (a *healthAnswer) conclude(k workloadKind, name string) {
	restarted := ""
	for _, i := range a.Instances {
		if i.Restarts > 0 && restarted == "" {
			restarted = fmt.Sprintf("the instance %s restarted %d times", i.Name, i.Restarts) + a.Probes.restartCause(i.Name)
		}
	}
	a.Healthy = a.Signal == "green" && len(a.Problems) == 0 && len(a.Errors) == 0 && restarted == ""
	bad := a.Signal == "red" || a.Signal == "orange"
	command := k.path + " %s " + name
	switch {
	case bad && len(a.Errors) > 0:
		a.Cause, a.Next = causeOf(a.Errors[0]), fmt.Sprintf(command, "errors")
	case len(a.Problems) > 0:
		a.Cause, a.Next = a.Problems[0], fmt.Sprintf(command, "status")
	case restarted != "" && len(a.Errors) == 0:
		a.Cause, a.Next = restarted, fmt.Sprintf(command, "logs")
	case len(a.Errors) > 0:
		a.Cause, a.Next = causeOf(a.Errors[0]), fmt.Sprintf(command, "errors")
	case bad:
		a.Cause, a.Next = orDefault(a.Detail, "the platform gives no reason"), fmt.Sprintf(command, "status")
	case a.Step != "":
		a.Next = fmt.Sprintf(command, "status")
	}
}

func causeOf(e errorGroup) string {
	if root := rootCause(e.Stack); root != "" {
		return cut(e.Message+": "+root, 500)
	}
	return cut(e.Message, 500)
}
