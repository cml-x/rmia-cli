package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

type camelRoute struct {
	ID              string  `json:"id"`
	State           string  `json:"state"`
	Exchanges       int64   `json:"exchanges"`
	Failed          int64   `json:"failed"`
	FailuresHandled int64   `json:"failuresHandled"`
	Inflight        int64   `json:"inflight"`
	MeanMs          float64 `json:"meanDurationMs"`
	LastError       *struct {
		Time    string `json:"time"`
		Message string `json:"message"`
		TraceID string `json:"traceId,omitempty"`
	} `json:"lastError,omitempty"`
}

type routesAnswer struct {
	about
	// Started and Total count the routes of one instance.
	Started int          `json:"started"`
	Total   int          `json:"total"`
	Routes  []camelRoute `json:"routes"`
	Note    string       `json:"note,omitempty"`
}

func newRoutesCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	p := period{usual: defaultWindow}
	cmd := &cobra.Command{
		Use:   "routes <name>",
		Short: "Show the Camel routes of an integration with what each processed",
		Long: k.longOf(`Shows the Camel routes of a running integration: for each, the messages processed and failed in the
period, those in progress, the average time one took since the instance started, and the last error
in the logs that names the route.
A failure the route handled itself, with onException for instance, is counted apart.

The integration reports how many of its routes are started, not which: when some are not, the state
of each is unknown. When the integration is not running, its routes are stopped and note says so; the
counters are then what they did in the period. A route appears once it is reported, and the counters are read in steps, so a
message of the last minute can be missing.

`+logsAreData,
			k.needs(), "nothing.", "one line per route; with -o json, the same with the last error of each.", "",
			"rmia integration errors <name>, or rmia integration traces <name> --errors."),
		Example: "  rmia integration routes orders\n  rmia integration routes orders --since 1h",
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
			answer, err := o.readRoutes(ctx, d, from, to)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				if answer.Total > 0 {
					fmt.Fprintf(w, "%d of %d routes started\n", answer.Started, answer.Total)
				}
				if len(answer.Routes) > 0 {
					tw := table(w)
					fmt.Fprintln(tw, "ROUTE\tSTATE\tPROCESSED\tFAILED\tHANDLED\tIN PROGRESS\tMEAN (MS)\tLAST ERROR")
					for _, r := range answer.Routes {
						last := "-"
						if r.LastError != nil {
							last = r.LastError.Time + " " + shortLine(r.LastError.Message, 80)
						}
						fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\t%v\t%s\n", r.ID, r.State, r.Exchanges, r.Failed, r.FailuresHandled, r.Inflight, plainNumber(r.MeanMs), last)
					}
					tw.Flush()
				}
				if answer.Note != "" {
					fmt.Fprintln(w, answer.Note)
				}
			})
		},
	}
	s.bindEnv(cmd)
	p.bind(cmd)
	out.bind(cmd)
	return cmd
}

// increase is what a counter counted in the period. It starts again from zero with its instance;
// one that appears well after the start of the period counted from zero too.
func increase(samples []sample, from time.Time) float64 {
	total := 0.0
	if lead := samples[0].at - from.Unix(); lead > int64(10*time.Minute/time.Second) {
		total = samples[0].value
	}
	for i := 1; i < len(samples); i++ {
		if step := samples[i].value - samples[i-1].value; step >= 0 {
			total += step
		} else {
			total += samples[i].value
		}
	}
	return total
}

// readRoutes reads the metrics of the routes and, when the period ends now, the state of the
// integration: what it reported last outlives it.
func (o observed) readRoutes(ctx context.Context, d Deps, from, to time.Time) (routesAnswer, error) {
	answer := routesAnswer{about: o.about(from, to), Routes: []camelRoute{}}
	var group []groupMetric
	var err, stateErr error
	var v view
	current := observeNow().Sub(to) < time.Minute
	var wait sync.WaitGroup
	wait.Add(1)
	go func() { defer wait.Done(); group, err = o.readGroup(ctx, "routes", "", from, to) }()
	if current {
		_, v, stateErr = o.kind.readView(ctx, d, o.target, o.name)
	}
	wait.Wait()
	if err != nil {
		return answer, err
	}
	routes := map[string]*camelRoute{}
	route := func(id string) *camelRoute {
		if routes[id] == nil {
			routes[id] = &camelRoute{ID: id, State: "unknown"}
		}
		return routes[id]
	}
	for _, m := range group {
		lines := seriesOf(m.Result)
		newest := int64(0)
		for _, line := range lines {
			newest = max(newest, line.samples[len(line.samples)-1].at)
		}
		for _, line := range lines {
			last := line.samples[len(line.samples)-1]
			id := line.labels["routeid"]
			switch m.ID {
			case "routesRunning", "routesAdded":
				// An instance that is gone stops reporting; those left hold the same routes.
				if last.at < newest {
					continue
				}
				if m.ID == "routesAdded" {
					answer.Total = max(answer.Total, int(last.value))
				} else if answer.Started == 0 || int(last.value) < answer.Started {
					answer.Started = int(last.value)
				}
				continue
			}
			if id == "" {
				continue
			}
			switch m.ID {
			case "exchangesTotal":
				route(id).Exchanges += int64(increase(line.samples, from) + 0.5)
			case "exchangesFailed":
				route(id).Failed += int64(increase(line.samples, from) + 0.5)
			case "failuresHandled":
				route(id).FailuresHandled += int64(increase(line.samples, from) + 0.5)
			case "exchangesInflight":
				route(id).Inflight = int64(last.value)
			case "processingTimeAvg":
				route(id).MeanMs = rounded(last.value)
			}
		}
	}
	known := stateErr == nil && v.State.Label != ""
	stopped := current && known && len(v.Instances) == 0
	if stopped {
		answer.Started = 0
	}
	for _, r := range routes {
		if stopped {
			r.State, r.Inflight = "stopped", 0
		} else if answer.Total > 0 && answer.Started >= answer.Total {
			r.State = "started"
		}
		answer.Routes = append(answer.Routes, *r)
	}
	sort.Slice(answer.Routes, func(i, j int) bool { return answer.Routes[i].ID < answer.Routes[j].ID })
	switch {
	case len(answer.Routes) == 0 && answer.Total == 0:
		answer.Note = "The integration reported nothing in the period: it did not run, or it reports no metrics."
		return answer, nil
	case len(answer.Routes) < answer.Total:
		answer.Note = fmt.Sprintf("%d of the %d routes are not listed: they have reported no message.", answer.Total-len(answer.Routes), answer.Total)
	}
	switch {
	case !current:
	case !known:
		answer.Note = strings.TrimSpace(answer.Note + " Its state could not be read: the routes are as it last reported them.")
	case stopped:
		answer.Note = strings.TrimSpace("The integration is not running (" + v.State.Label + "): what follows is what it did in the period. " + answer.Note)
	case v.State.Signal != "green":
		answer.Note = strings.TrimSpace("The integration is not ready (" + v.State.Label + "): the routes are as it last reported them. " + answer.Note)
	}
	where, err := o.logWhere(logSearch{level: "error"})
	if err != nil {
		return answer, err
	}
	lines, err := o.lines(ctx, where, "DESC", from, to, 0, usualLines)
	if err != nil {
		if !errors.Is(err, errNoLogs) {
			answer.Note = strings.TrimSpace(answer.Note + " The last errors could not be read: " + err.Error() + ".")
		}
		return answer, nil
	}
	for i := range answer.Routes {
		r := &answer.Routes[i]
		for _, line := range lines {
			if line.Logger == r.ID || namesRoute(line.Message+"\n"+line.Stack, r.ID) {
				r.LastError = &struct {
					Time    string `json:"time"`
					Message string `json:"message"`
					TraceID string `json:"traceId,omitempty"`
				}{line.Time, cut(line.Message, 500), line.TraceID}
				break
			}
		}
	}
	return answer, nil
}

// namesRoute tells a text that names a route as Camel writes it: a whole word.
func namesRoute(text, id string) bool {
	part := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_'
	}
	for at := 0; ; {
		i := strings.Index(text[at:], id)
		if i < 0 {
			return false
		}
		start, end := at+i, at+i+len(id)
		if (start == 0 || !part(text[start-1])) && (end == len(text) || !part(text[end])) {
			return true
		}
		at = end
	}
}
