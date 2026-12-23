package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// outputFlag lets a command print its answer as text for people, or as JSON for scripts and
// agents: the JSON is what the platform answered.
type outputFlag struct{ format string }

func (o *outputFlag) bind(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&o.format, "output", "o", "text", "text, or json for scripts and agents: the answer of the platform as it is")
}

func (o *outputFlag) json() (bool, error) {
	switch o.format {
	case "text", "":
		return false, nil
	case "json":
		return true, nil
	}
	return false, fmt.Errorf("--output is text or json, not %q", o.format)
}

// print writes v as JSON with -o json, or runs text otherwise.
func (o *outputFlag) print(w io.Writer, v any, text func()) error {
	asJSON, err := o.json()
	if err != nil {
		return err
	}
	if !asJSON {
		text()
		return nil
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}

func table(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
}

// The colors of the console: green, orange, red, and gray for what is idle or moving.
var signalColors = map[string]string{
	"green":  "\x1b[32m",
	"orange": "\x1b[33m",
	"red":    "\x1b[31m",
	"blue":   "\x1b[34m",
	"gray":   "\x1b[90m",
}

// mark is a state as the console shows it: a colored dot and its label. Without a terminal,
// the color is written out, so that the signal reads the same in a log or to an agent.
func mark(w io.Writer, signal, label string) string {
	if signal == "" {
		signal = "gray"
	}
	if isTerminal(w) {
		return signalColors[signal] + "●\x1b[0m " + label
	}
	return label + " (" + signal + ")"
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// orDash is a value, or a dash when there is none.
func orDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

// waitFlag makes a command follow what it started until it settles.
type waitFlag struct {
	timeout time.Duration
	// most is the longest the command waits, when it has a limit.
	most time.Duration
}

func (f *waitFlag) bind(cmd *cobra.Command) {
	limit := ""
	if f.most > 0 {
		limit = fmt.Sprintf("; never more than %s, after which the deployment goes on by itself", f.most)
	}
	cmd.Flags().DurationVar(&f.timeout, "wait", 0, "follow the deployment until it settles, for at most this long, such as 5m (default: do not wait)"+limit)
}

// pollInterval is how often a deployment is read again, as the console does while it moves.
var pollInterval = 10 * time.Second

// until reads the state every pollInterval until settled says so, or the time is up. It waits
// before the first read: just after a deployment starts, the platform still gives the former state.
func (f *waitFlag) until(ctx context.Context, read func(context.Context) (settled bool, err error)) error {
	if f.timeout <= 0 {
		return nil
	}
	timeout := f.timeout
	if f.most > 0 {
		timeout = min(timeout, f.most)
	}
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(pollInterval, time.Until(deadline))):
		}
		settled, err := read(ctx)
		if err != nil || settled {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("still not settled after %s, and it goes on: follow it with the status command", timeout)
		}
	}
}

// newDeployment tells whether the state read is the one of the deployment just started, and not
// of the one before it, by when each started. A platform that does not say when is believed.
func newDeployment(former, now string) bool { return now == "" || now != former }

// settingsFlags take settings as the console's form writes them: from a JSON file, then from
// --set key=value, a dotted key reaching into an object and a JSON value kept as JSON.
type settingsFlags struct {
	file string
	sets []string
}

func (s *settingsFlags) bind(cmd *cobra.Command, what string) {
	cmd.Flags().StringVar(&s.file, "file", "", "JSON file of the "+what+", as the console writes them")
	cmd.Flags().StringArrayVar(&s.sets, "set", nil, "one setting, key=value; a dotted key reaches into an object (wireguard.port=51830), a JSON value is kept as JSON")
}

func (s *settingsFlags) given() bool { return s.file != "" || len(s.sets) > 0 }

func (s *settingsFlags) read() (map[string]any, error) {
	settings := map[string]any{}
	if s.file != "" {
		data, err := os.ReadFile(s.file)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &settings); err != nil {
			return nil, fmt.Errorf("%s is not a JSON object: %w", s.file, err)
		}
	}
	for _, set := range s.sets {
		key, raw, ok := strings.Cut(set, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("--set %q: write key=value", set)
		}
		var value any = raw
		var parsed any
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			value = parsed
		}
		place := settings
		parts := strings.Split(strings.TrimSpace(key), ".")
		for _, part := range parts[:len(parts)-1] {
			next, ok := place[part].(map[string]any)
			if !ok {
				next = map[string]any{}
				place[part] = next
			}
			place = next
		}
		place[parts[len(parts)-1]] = value
	}
	return settings, nil
}
