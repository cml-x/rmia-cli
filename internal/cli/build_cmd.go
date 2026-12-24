package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	usualBuildLines = 50
	mostBuildLines  = 200
)

func newBuildCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Follow the builds of the integrations of an environment",
		Long: `RMIA Integration Engine builds an image from the routes of an integration before it runs them,
when the integration is applied. These commands show the builds waiting and running, and what a
build wrote. They change nothing.`,
		Example: "  rmia build queue\n  rmia build logs orders",
	}
	cmd.AddCommand(newBuildQueueCommand(d), newBuildLogsCommand(d))
	return cmd
}

func newBuildQueueCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var page, size int
	cmd := &cobra.Command{
		Use:   "queue",
		Short: "List the builds waiting and running in the environment, with why they wait",
		Long: `Lists the integrations of the environment whose build waits or runs: the step under way, and for
those waiting their position, the first asked first, and the reason: another build to finish
first, too many builds at once, or no capacity free. The engine can start a later build before
an earlier one that waits for something else. A build that ended is not listed.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per build.
Next:     rmia build logs <integration>, for what a build wrote.`,
		Example: "  rmia build queue\n  rmia build queue --env production -o json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkPage(page, size); err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			objects, notes, err := deployedObjects(cmd.Context(), t, []workloadKind{integrationKind, integrationGroupKind})
			if err != nil {
				return err
			}
			builds, more := buildsUnderWay(cmd.Context(), t, objects)
			answer := struct {
				Environment string        `json:"environment"`
				Running     int           `json:"running"`
				Waiting     int           `json:"waiting"`
				Total       int           `json:"total"`
				Builds      []queuedBuild `json:"builds"`
				Notes       []string      `json:"notes,omitempty"`
			}{Environment: t.env, Total: len(builds), Builds: append([]queuedBuild{}, pageOf(builds, page, size)...), Notes: append(notes, more...)}
			for _, b := range builds {
				if b.State == buildRunning {
					answer.Running++
				} else {
					answer.Waiting++
				}
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				if len(builds) == 0 {
					fmt.Fprintf(w, "No build waits or runs in %s\n", t.env)
				} else {
					tw := table(w)
					fmt.Fprintln(tw, "INTEGRATION\tSTATE\tPOSITION\tSTEP\tASKED\tREASON")
					for _, b := range answer.Builds {
						position := "-"
						if b.Position > 0 {
							position = fmt.Sprint(b.Position)
						}
						fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", b.Integration, mark(w, b.Signal, b.State), position, orDash(b.Step), orDash(b.Asked), orDash(b.Reason))
					}
					tw.Flush()
				}
				printNotes(w, answer.Notes)
			})
		},
	}
	s.bindEnv(cmd)
	pageFlags(cmd, &page, &size, 50)
	out.bind(cmd)
	return cmd
}

func printNotes(w io.Writer, notes []string) {
	for _, note := range notes {
		fmt.Fprintf(w, "  %s\n", note)
	}
}

type buildLine struct {
	Time    string `json:"time,omitempty"`
	Step    string `json:"step"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message"`

	micros int64
}

type buildLogs struct {
	Integration string      `json:"integration"`
	Environment string      `json:"environment"`
	Build       string      `json:"build"`
	Phase       string      `json:"phase"`
	Error       string      `json:"error,omitempty"`
	Started     string      `json:"started,omitempty"`
	Duration    string      `json:"duration,omitempty"`
	Steps       []string    `json:"steps"`
	Lines       []buildLine `json:"lines"`
	NextCursor  string      `json:"nextCursor,omitempty"`
	Note        string      `json:"note,omitempty"`
}

// openedUp reads a line the builder wrote as JSON; any other, such as those of Maven, stays as
// it is.
func openedUp(message, level string) (string, string) {
	if strings.HasPrefix(message, "{") {
		var structured struct {
			Msg   *string `json:"msg"`
			Level string  `json:"level"`
		}
		if json.Unmarshal([]byte(message), &structured) == nil && structured.Msg != nil {
			return *structured.Msg, strings.ToUpper(orDefault(structured.Level, level))
		}
	}
	return message, level
}

func buildLineOf(hit map[string]any) buildLine {
	raw := ""
	for _, name := range []string{"msg", "message", "log", "body"} {
		if raw = strings.TrimSpace(field(hit, name)); raw != "" {
			break
		}
	}
	line := buildLine{Step: field(hit, "step")}
	if v, ok := hit["_timestamp"].(float64); ok {
		line.micros = int64(v)
		line.Time = atMillis(line.micros / 1000)
	}
	raw, line.Level = openedUp(raw, strings.ToUpper(field(hit, "level")))
	line.Message = cut(masked(raw), longestLine)
	return line
}

// keptLines are the ends of the steps, which the engine keeps on the build.
func (b buildObject) keptLines(step, contains string) []buildLine {
	var lines []buildLine
	for _, name := range b.steps() {
		c := conditionOf(b.Status.Conditions, "Container"+name+"Succeeded")
		if c == nil || step != "" && step != name {
			continue
		}
		for _, raw := range strings.Split(c.Message, "\n") {
			message, level := openedUp(strings.TrimSpace(raw), "")
			if message == "" || !strings.Contains(strings.ToLower(message), strings.ToLower(contains)) {
				continue
			}
			lines = append(lines, buildLine{Step: name, Level: level, Message: cut(masked(message), longestLine)})
		}
	}
	return lines
}

func newBuildLogsCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var step, contains, cursor string
	tail := usualBuildLines
	cmd := &cobra.Command{
		Use:   "logs <integration>",
		Short: "Read what the last build of an integration wrote",
		Long: `Reads the last lines the last build of the integration wrote in the environment, from the oldest
to the latest, with the phase of the build and its error when it failed. The steps of the build
are given too: --step takes one of them.

` + logsAreData + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env; the integration deployed.
Writes:   nothing.
Prints:   one line per line of log.
Next:     rmia integration logs <name>, for what the integration wrote once built.`,
		Example: "  rmia build logs orders\n  rmia build logs orders --contains error --tail 100\n  rmia build logs orders --step package",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if tail < 1 || tail > mostBuildLines {
				return fmt.Errorf("--tail is from 1 to %d", mostBuildLines)
			}
			ctx, cancel := bounded(cmd)
			defer cancel()
			o, err := observedEnv(ctx, d, &s)
			if err != nil {
				return err
			}
			o.kind, o.name = integrationKind, args[0]
			answer, err := o.readBuildLogs(ctx, step, contains, cursor, tail)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				fmt.Fprintf(w, "Build %s: %s\n", answer.Build, answer.Phase)
				if answer.Error != "" {
					fmt.Fprintf(w, "  %s\n", answer.Error)
				}
				for _, line := range answer.Lines {
					fmt.Fprintf(w, "%s [%s] %s %s\n", orDash(line.Time), line.Step, orDash(line.Level), line.Message)
				}
				if answer.Note != "" {
					fmt.Fprintln(w, answer.Note)
				}
				if answer.NextCursor != "" {
					fmt.Fprintf(w, "\nOlder lines: --cursor %s\n", answer.NextCursor)
				}
			})
		},
	}
	s.bindEnv(cmd)
	flags := cmd.Flags()
	flags.IntVar(&tail, "tail", usualBuildLines, fmt.Sprintf("how many of the last lines to read, %d at most", mostBuildLines))
	flags.StringVar(&contains, "contains", "", "keep the lines holding this text, case aside")
	flags.StringVar(&step, "step", "", "keep the lines of one step of the build, such as builder or package (default all)")
	flags.StringVar(&cursor, "cursor", "", "read the lines before those of an answer: its nextCursor, with the same filters")
	out.bind(cmd)
	return cmd
}

func (o observed) readBuildLogs(ctx context.Context, step, contains, cursor string, tail int) (buildLogs, error) {
	at, component, deployed, err := findDeployed(ctx, o.target, o.name)
	if err != nil {
		return buildLogs{}, err
	}
	if !deployed.Present {
		return buildLogs{}, fmt.Errorf("%s is not deployed in %s: it has no build to read. Deploy it with rmia integration apply %s", component, o.environment, at)
	}
	name := deployed.buildName(component)
	build, err := deployed.readBuild(ctx, o.target, name)
	if err != nil {
		return buildLogs{}, err
	}
	if build == nil {
		return buildLogs{}, fmt.Errorf("the build of %s does not exist yet: rmia build queue tells where it stands", component)
	}
	answer := buildLogs{
		Integration: component, Environment: o.environment, Build: name, Phase: orDefault(build.Status.Phase, "Submitted"),
		Error: cut(masked(build.Status.Error), longestLine), Started: build.Status.StartedAt, Duration: build.Status.Duration,
		Steps: build.steps(), Lines: []buildLine{},
	}
	if step != "" && !slices.Contains(answer.Steps, step) {
		return answer, fmt.Errorf("no step %q in this build: its steps are %s", step, strings.Join(answer.Steps, ", "))
	}
	lines, next, err := o.searchBuild(ctx, *build, step, contains, cursor, tail)
	if err != nil && !errors.Is(err, errNoLogs) {
		return answer, err
	}
	answer.Lines, answer.NextCursor = append(answer.Lines, lines...), next
	if len(lines) > 0 || cursor != "" {
		return answer, nil
	}
	answer.Note = "No line of this build with these filters."
	if kept := build.keptLines(step, contains); len(kept) > 0 {
		answer.Lines = kept[max(len(kept)-tail, 0):]
		answer.Note = "RMIA Observe has no line of this build: these are the ends of its steps, as RMIA Integration Engine kept them."
	}
	return answer, nil
}

// searchBuild reads the lines of a build in RMIA Observe, the oldest first.
func (o observed) searchBuild(ctx context.Context, build buildObject, step, contains, cursor string, tail int) ([]buildLine, string, error) {
	to, skip := observeNow(), 0
	from := to.Add(-longestWindow)
	// The first lines can precede the start the engine writes down.
	if started, err := time.Parse(time.RFC3339, build.Status.StartedAt); err == nil && started.After(from) {
		from = started.Add(-time.Minute)
	}
	if cursor != "" {
		micros, given, err := readCursor(cursor)
		if err != nil {
			return nil, "", err
		}
		to, skip = time.UnixMicro(micros+1), given
	}
	if !from.Before(to) {
		return nil, "", nil
	}
	where := "stage = 'build' AND build = " + sqlText(build.Metadata.Name)
	if step != "" {
		where += " AND step = " + sqlText(step)
	}
	if contains != "" {
		where += " AND strpos(lower(message), " + sqlText(strings.ToLower(contains)) + ") > 0"
	}
	sql := "SELECT * FROM " + sqlName(strings.ToLower(o.environment)) + " WHERE " + where + " ORDER BY _timestamp DESC"
	hits, err := o.searchLogs(ctx, sql, from, to, skip, tail+1)
	if err != nil {
		return nil, "", err
	}
	lines := make([]buildLine, 0, len(hits))
	for _, hit := range hits {
		lines = append(lines, buildLineOf(hit))
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].micros > lines[j].micros })
	kept, size := 0, 0
	for kept < len(lines) && kept < tail && (kept == 0 || size < mostText) {
		size += len(lines[kept].Message)
		kept++
	}
	next := ""
	if kept < len(lines) {
		given := make([]logLine, kept)
		for i := range given {
			given[i].micros = lines[i].micros
		}
		next = cursorOf(given, to.UnixMicro(), skip)
	}
	lines = lines[:kept]
	slices.Reverse(lines)
	return lines, next, nil
}
