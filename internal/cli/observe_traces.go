package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type traceLine struct {
	TraceID    string  `json:"traceId"`
	Start      string  `json:"start"`
	DurationMs float64 `json:"durationMs"`
	Operation  string  `json:"operation"`
	Spans      int     `json:"spans"`
	Errors     int     `json:"errors"`
}

type tracesAnswer struct {
	about
	Traces     []traceLine `json:"traces"`
	NextCursor string      `json:"nextCursor,omitempty"`
	Note       string      `json:"note,omitempty"`
}

func newTracesCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	var longer time.Duration
	var failed bool
	var cursor string
	limit := 20
	p := period{usual: defaultWindow}
	masks := ""
	if k.ofAIGateway() {
		masks = " The questions\nand the answers of the models are not kept in them."
	}
	cmd := &cobra.Command{
		Use:   "traces <name>",
		Short: "Find the traces of the calls " + k.a() + " handled",
		Long: k.longOf("Finds the traces "+k.a()+" took part in, the latest first: a trace follows one call through what\n"+
			"handled it, with the time each step took."+masks,
			k.needs(), "nothing.", "one line per trace; with -o json, the same, and nextCursor when others are left.", "",
			"rmia trace show <trace>."),
		Example: "  " + k.path + " traces <name>\n  " + k.path + " traces <name> --since 1h --errors\n  " + k.path + " traces <name> --longer 2s",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := limitOf(limit, 100); err != nil {
				return err
			}
			if longer < 0 {
				return errors.New("--longer is a duration, such as 500ms or 2s")
			}
			skip := 0
			if cursor != "" {
				var err error
				if skip, err = strconv.Atoi(cursor); err != nil || skip < 0 || skip > 10_000 {
					return errors.New("--cursor is the nextCursor of an answer, as it was given")
				}
			}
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
			answer, err := o.readTraces(ctx, from, to, longer, failed, skip, limit)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				if len(answer.Traces) > 0 {
					tw := table(w)
					fmt.Fprintln(tw, "TRACE\tSTART\tDURATION\tSTEPS\tERRORS\tOPERATION")
					for _, t := range answer.Traces {
						fmt.Fprintf(tw, "%s\t%s\t%v ms\t%d\t%d\t%s\n", t.TraceID, t.Start, t.DurationMs, t.Spans, t.Errors, t.Operation)
					}
					tw.Flush()
				}
				if answer.Note != "" {
					fmt.Fprintln(w, answer.Note)
				}
				if answer.NextCursor != "" {
					fmt.Fprintf(w, "\nOlder traces: --cursor %s\n", answer.NextCursor)
				}
			})
		},
	}
	s.bindEnv(cmd)
	p.bind(cmd)
	cmd.Flags().DurationVar(&longer, "longer", 0, "keep the traces with a step at least this long, such as 500ms or 2s")
	cmd.Flags().BoolVar(&failed, "errors", false, "keep the traces with a step in error")
	cmd.Flags().IntVar(&limit, "limit", limit, "how many traces to give, 100 at most")
	cmd.Flags().StringVar(&cursor, "cursor", "", "read the traces after those of an answer: its nextCursor, with the same filters and the same until")
	out.bind(cmd)
	return cmd
}

func (o observed) tracesQuery(from, to time.Time) url.Values {
	return url.Values{"environment": {o.environment}, "start": {strconv.FormatInt(from.Unix(), 10)}, "end": {strconv.FormatInt(to.Unix(), 10)}}
}

func (o observed) readTraces(ctx context.Context, from, to time.Time, longer time.Duration, failed bool, skip, limit int) (tracesAnswer, error) {
	answer := tracesAnswer{about: o.about(from, to), Traces: []traceLine{}}
	query := o.tracesQuery(from, to)
	query.Set("serviceName", o.component)
	query.Set("limit", strconv.Itoa(limit))
	query.Set("offset", strconv.Itoa(skip))
	if longer > 0 {
		query.Set("minDuration", strconv.FormatInt(max(longer.Milliseconds(), 1), 10))
	}
	if failed {
		query.Set("errors", "true")
	}
	var read struct {
		More   bool `json:"more"`
		Traces []struct {
			TraceID    string  `json:"traceId"`
			Start      int64   `json:"start"`
			DurationMs float64 `json:"durationMs"`
			Operation  string  `json:"operation"`
			Spans      int     `json:"spans"`
			Errors     int     `json:"errors"`
		} `json:"traces"`
	}
	if err := o.read(ctx, http.MethodGet, "/traces/"+o.organization(), query, nil, &read); err != nil {
		return answer, err
	}
	for _, t := range read.Traces {
		answer.Traces = append(answer.Traces, traceLine{t.TraceID, atMillis(t.Start), t.DurationMs, masked(t.Operation), t.Spans, t.Errors})
	}
	if read.More {
		answer.NextCursor = strconv.Itoa(skip + limit)
	}
	if len(answer.Traces) == 0 {
		answer.Note = "No trace in the period with these filters."
	}
	return answer, nil
}

type span struct {
	SpanID     string  `json:"spanId"`
	ParentID   string  `json:"parentId,omitempty"`
	Service    string  `json:"service"`
	Operation  string  `json:"operation"`
	OffsetMs   int64   `json:"offsetMs"`
	DurationMs float64 `json:"durationMs"`
	Error      bool    `json:"error,omitempty"`
	Message    string  `json:"message,omitempty"`
	RouteID    string  `json:"routeId,omitempty"`
	Component  string  `json:"component,omitempty"`
	URI        string  `json:"uri,omitempty"`
	HTTPStatus string  `json:"httpStatus,omitempty"`
}

type traceAnswer struct {
	TraceID     string  `json:"traceId"`
	Environment string  `json:"environment"`
	Start       string  `json:"start"`
	DurationMs  float64 `json:"durationMs"`
	Errors      int     `json:"errors"`
	Spans       []span  `json:"spans"`
	Note        string  `json:"note,omitempty"`
}

var traceID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newTraceCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trace",
		Short: "Follow one call through the integrations and the gateways that handled it",
		Long: `Shows a trace kept by RMIA Observe. rmia integration traces, rmia api gateway traces and rmia ai
gateway traces find them, and the lines of the logs carry the trace they belong to.`,
		Example: "  rmia trace show 4bf92f3577b34da6a3ce929d0e0e4736",
	}
	cmd.AddCommand(newTraceShowCommand(d))
	return cmd
}

func newTraceShowCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	limit := 100
	p := period{usual: longestWindow}
	cmd := &cobra.Command{
		Use:   "show <trace>",
		Short: "Show the steps of a trace, with the time each took and its error",
		Long: `Shows the steps of one trace in the environment, in the order they started: what ran them, how long
each took, and the error of those that failed. The Camel steps give their route and their address.

` + logsAreData + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per step; with -o json, the same with the parent of each.
Next:     rmia integration logs <name> --around <time>.`,
		Example: "  rmia trace show 4bf92f3577b34da6a3ce929d0e0e4736",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := limitOf(limit, 500); err != nil {
				return err
			}
			id := strings.ToLower(args[0])
			if !traceID.MatchString(id) {
				return errors.New("a trace is named by 32 hexadecimal digits")
			}
			from, to, err := p.window()
			if err != nil {
				return err
			}
			ctx, cancel := bounded(cmd)
			defer cancel()
			o, err := observedEnv(ctx, d, &s)
			if err != nil {
				return err
			}
			answer, err := o.readTrace(ctx, id, from, to, limit)
			if err != nil {
				return err
			}
			return out.print(cmd.OutOrStdout(), answer, func() { printTrace(cmd.OutOrStdout(), answer) })
		},
	}
	s.bindEnv(cmd)
	p.bind(cmd)
	cmd.Flags().IntVar(&limit, "limit", limit, "how many steps to show, 500 at most; those in error are always kept")
	out.bind(cmd)
	return cmd
}

func (o observed) readTrace(ctx context.Context, id string, from, to time.Time, limit int) (traceAnswer, error) {
	answer := traceAnswer{TraceID: id, Environment: o.environment, Spans: []span{}}
	var read struct {
		More  bool `json:"more"`
		Spans []struct {
			span
			Start int64 `json:"start"`
		} `json:"spans"`
	}
	if err := o.read(ctx, http.MethodGet, "/traces/"+o.organization()+"/"+id, o.tracesQuery(from, to), nil, &read); err != nil {
		return answer, err
	}
	if len(read.Spans) == 0 {
		return answer, fmt.Errorf("no trace %s in %s over the period", id, o.environment)
	}
	start := read.Spans[0].Start
	answer.Start = atMillis(start)
	leftOut := 0
	for _, one := range read.Spans {
		one.OffsetMs = one.Start - start
		answer.DurationMs = max(answer.DurationMs, float64(one.OffsetMs)+one.DurationMs)
		if one.Error {
			answer.Errors++
		} else if len(answer.Spans) >= limit {
			leftOut++
			continue
		}
		one.Operation, one.Message, one.URI = masked(one.Operation), cut(masked(one.Message), longestLine), masked(one.URI)
		answer.Spans = append(answer.Spans, one.span)
	}
	answer.DurationMs = rounded(answer.DurationMs)
	switch {
	case read.More:
		answer.Note = "The trace is longer than what is read of one: its last steps are missing."
	case leftOut > 0:
		answer.Note = fmt.Sprintf("%d steps without error are left out.", leftOut)
	}
	return answer, nil
}

func printTrace(w io.Writer, answer traceAnswer) {
	fmt.Fprintf(w, "Trace %s   %s, %v ms, %d in error\n", answer.TraceID, answer.Start, answer.DurationMs, answer.Errors)
	depth := map[string]int{}
	for _, one := range answer.Spans {
		if above, known := depth[one.ParentID]; known {
			depth[one.SpanID] = above + 1
		} else {
			depth[one.SpanID] = 0
		}
		what := one.Operation
		if one.URI != "" {
			what += " " + one.URI
		}
		state := ""
		if one.Error {
			state = "   ERROR " + shortLine(one.Message, 160)
		}
		fmt.Fprintf(w, "%6d ms %s%s %s (%v ms)%s\n", one.OffsetMs, strings.Repeat("  ", min(depth[one.SpanID], 12)), one.Service, what, one.DurationMs, state)
	}
	if answer.Note != "" {
		fmt.Fprintln(w, answer.Note)
	}
}
