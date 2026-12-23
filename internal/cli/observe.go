package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/platform"
)

// What RMIA Observe keeps of an object: its logs, its metrics and its traces. They are read
// through the monitoring app of the console with the token of the user, who reads there what they
// may read here. The object is found in the environment first, so that its name, its business
// unit and its environment are those the platform knows: nothing a caller writes reaches a query
// before that.

const (
	observeBase    = "/robserve/api"
	observeTimeout = 20 * time.Second
	defaultWindow  = 24 * time.Hour
	longestWindow  = 7 * 24 * time.Hour
)

var observeNow = time.Now

// observed is an object of an environment whose logs, metrics and traces are read.
type observed struct {
	target
	kind        workloadKind
	name        string // as the caller gave it
	component   string
	environment string // as RMIA Observe knows it: its alias
	platformURL string
}

// observedEnv gives the environment as RMIA Observe knows it. It is always looked up among those
// the user sees in the business unit, even when it is the one of rmia set-env.
func observedEnv(ctx context.Context, d Deps, s *scope) (observed, error) {
	t, err := s.inEnv(ctx, d)
	if err != nil {
		return observed{}, err
	}
	env, err := findEnvironment(ctx, t, t.env)
	if err != nil {
		return observed{}, err
	}
	c, err := d.Context.Load()
	if err != nil {
		return observed{}, err
	}
	t.env = env.Name
	o := observed{target: t, environment: env.Alias, platformURL: strings.TrimRight(c.PlatformURL, "/")}
	if o.environment == "" {
		o.environment = env.Name
	}
	return o, nil
}

func (k workloadKind) observe(ctx context.Context, d Deps, s *scope, name string) (observed, error) {
	o, err := observedEnv(ctx, d, s)
	if err != nil {
		return o, err
	}
	at, err := k.locate(ctx, o.target, name)
	if err != nil {
		return o, err
	}
	o.kind, o.name = k, name
	o.component, err = k.componentOf(ctx, o.target, at)
	return o, err
}

// read calls the monitoring app. A refusal says whose data was asked: the session itself was
// accepted just before, when the environment was looked up.
func (o observed) read(ctx context.Context, method, path string, query url.Values, in, out any) error {
	address := o.platformURL + observeBase + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	err := o.call(ctx, method, address, in, out)
	var refused *platform.APIError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("RMIA Observe did not answer within %s: ask for a shorter period with --since", observeTimeout)
	case !errors.As(err, &refused):
		return err
	case refused.Status == http.StatusUnauthorized || refused.Status == http.StatusForbidden:
		return fmt.Errorf("RMIA Observe refused: you have no access to the data of the business unit %s", o.businessUnit)
	case refused.Status == http.StatusNotFound:
		return errNotOffered
	}
	return err
}

var errNotOffered = errors.New("RMIA Observe does not offer this reading yet on this platform")

// organization is the business unit in a path of the monitoring app.
func (o observed) organization() string { return url.PathEscape(o.businessUnit) }

// bounded limits the time of a reading.
func bounded(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return context.WithTimeout(cmd.Context(), observeTimeout)
}

// period is the window of a reading, from --since and --until.
type period struct {
	since, until string
	usual        time.Duration
}

func (p *period) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&p.since, "since", "", fmt.Sprintf("start of the period: how long ago, such as 15m, 6h or 2d, or a time such as 2026-01-31T08:00:00Z (default %s ago; 7 days at most)", shortDuration(p.usual)))
	cmd.Flags().StringVar(&p.until, "until", "", "end of the period, written as since (default now)")
}

func (p *period) window() (from, to time.Time, err error) {
	now := observeNow()
	to = now
	if p.until != "" {
		if to, err = momentOf(p.until, now); err != nil {
			return from, to, fmt.Errorf("--until: %w", err)
		}
	}
	from = to.Add(-p.usual)
	if p.since != "" {
		if from, err = momentOf(p.since, now); err != nil {
			return from, to, fmt.Errorf("--since: %w", err)
		}
	}
	switch {
	case !from.Before(to):
		return from, to, errors.New("the period is empty: --since is not before --until")
	case to.Sub(from) > longestWindow+time.Minute:
		return from, to, errors.New("the period is longer than 7 days: bring --since and --until closer")
	}
	return from, to, nil
}

var daysAgo = regexp.MustCompile(`^(\d{1,3})d$`)

// momentOf reads how long ago, or a time.
func momentOf(value string, now time.Time) (time.Time, error) {
	if m := daysAgo.FindStringSubmatch(value); m != nil {
		days, _ := strconv.Atoi(m[1])
		return now.Add(-time.Duration(days) * 24 * time.Hour), nil
	}
	if ago, err := time.ParseDuration(value); err == nil && ago >= 0 {
		return now.Add(-ago), nil
	}
	if at, err := time.Parse(time.RFC3339, value); err == nil {
		return at, nil
	}
	return now, fmt.Errorf("%q is neither a duration, such as 15m, 6h or 2d, nor a time, such as 2026-01-31T08:00:00Z", value)
}

func shortDuration(d time.Duration) string {
	if d%(24*time.Hour) == 0 && d > 24*time.Hour {
		return fmt.Sprintf("%d days", d/(24*time.Hour))
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return d.String()
}

func atMillis(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

// about says which object, in which environment and over which period an answer is.
type about struct {
	Environment string `json:"environment"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Since       string `json:"since"`
	Until       string `json:"until"`
}

func (o observed) about(from, to time.Time) about {
	return about{Environment: o.environment, Kind: o.kind.one, Name: o.component, Since: atMillis(from.UnixMilli()), Until: atMillis(to.UnixMilli())}
}

// The secrets a program can write in a log line or a trace, replaced before anyone reads them.
var (
	privateKeys  = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`)
	signedTokens = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]*`)
	bearers      = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]{6,}`)
	cookies      = regexp.MustCompile(`(?i)\b((?:set-)?cookie\\?["']?\s*[:=]\s*)[^\r\n]+`)
	inAddresses  = regexp.MustCompile(`://[^\s/:@]*:[^\s/@]+@`)
	keyed        = regexp.MustCompile(`(?i)([\w.-]*(?:password|passwd|pwd|passphrase|secret|token|api[-_]?key|access[-_]?key|private[-_]?key|authorization|credential)s?(?:\\*["'])?\s*[:=]\s*)` +
		`(\\+"[^"\\]*\\+"|"(?:[^"\\]|\\.)*"|'[^']*'|(?:(?:bearer|basic|digest)\s+)?[^\s,;&"'}\])]+)`)
)

const hidden = "***"

func masked(text string) string {
	text = privateKeys.ReplaceAllString(text, hidden)
	text = cookies.ReplaceAllString(text, "${1}"+hidden)
	text = keyed.ReplaceAllString(text, "${1}"+hidden)
	text = bearers.ReplaceAllString(text, "${1} "+hidden)
	text = signedTokens.ReplaceAllString(text, hidden)
	return inAddresses.ReplaceAllString(text, "://"+hidden+"@")
}

// cut keeps the start of a text.
func cut(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

// limitOf refuses a number of results out of bounds.
func limitOf(limit, most int) error {
	if limit < 1 || limit > most {
		return fmt.Errorf("--limit is from 1 to %d", most)
	}
	return nil
}

// field reads a field of a record as text; the store writes some numbers as text.
func field(record map[string]any, name string) string {
	switch v := record[name].(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	default:
		return fmt.Sprint(v)
	}
}

// newObserveCommands are the readings of RMIA Observe for a kind of object.
func newObserveCommands(d Deps, k workloadKind) []*cobra.Command {
	if len(k.metrics) == 0 {
		return nil
	}
	commands := []*cobra.Command{newLogsCommand(d, k), newErrorsCommand(d, k), newMetricCommand(d, k), newHealthCommand(d, k)}
	if k.view == "integration" {
		commands = append(commands, newRoutesCommand(d, k))
	}
	if k.traced {
		commands = append(commands, newTracesCommand(d, k))
	}
	return commands
}
