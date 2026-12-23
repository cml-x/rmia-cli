package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	mostSeries  = 20
	usualPoints = 30
	mostPoints  = 200
)

type metric struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Unit        string `json:"unit"`
	group       string
}

// series is one line of a metric: its labels, and its samples in the order of time.
type series struct {
	labels  map[string]string
	samples []sample
}

type sample struct {
	at    int64 // seconds
	value float64
}

type rawSeries struct {
	Metric map[string]any `json:"metric"`
	Values [][2]any       `json:"values"`
}

// seriesOf reads the samples as the store writes them, [seconds, "value"], leaving out those
// that are no number: the average of nothing.
func seriesOf(raw []rawSeries) []series {
	read := make([]series, 0, len(raw))
	for _, r := range raw {
		one := series{labels: map[string]string{}}
		for name := range r.Metric {
			one.labels[name] = field(r.Metric, name)
		}
		for _, pair := range r.Values {
			at, ok := pair[0].(float64)
			value, err := strconv.ParseFloat(fmt.Sprint(pair[1]), 64)
			if ok && err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
				one.samples = append(one.samples, sample{int64(at), value})
			}
		}
		if len(one.samples) > 0 {
			read = append(read, one)
		}
	}
	return read
}

type groupMetric struct {
	ID        string      `json:"id"`
	Label     string      `json:"label"`
	Unit      string      `json:"unit"`
	Result    []rawSeries `json:"result"`
	Truncated bool        `json:"truncated"`
	Error     string      `json:"error"`
}

func (o observed) readGroup(ctx context.Context, group, only string, from, to time.Time) ([]groupMetric, error) {
	query := url.Values{
		"serviceName": {o.component}, "environment": {o.environment},
		"start": {strconv.FormatInt(from.Unix(), 10)}, "end": {strconv.FormatInt(to.Unix(), 10)},
	}
	if only != "" {
		query.Set("metric", only)
	}
	var answer struct {
		Metrics []groupMetric `json:"metrics"`
	}
	err := o.read(ctx, http.MethodGet, "/metrics/"+o.organization()+"/"+group, query, nil, &answer)
	return answer.Metrics, err
}

func (o observed) metricsOf(ctx context.Context, k workloadKind) ([]metric, error) {
	var all []metric
	for _, group := range k.metrics {
		var answer struct {
			Metrics []metric `json:"metrics"`
		}
		if err := o.read(ctx, http.MethodGet, "/metrics/"+o.organization()+"/"+group+"/definitions", nil, nil, &answer); err != nil {
			return nil, err
		}
		for _, m := range answer.Metrics {
			m.group = group
			all = append(all, m)
		}
	}
	return all, nil
}

func newMetricCommand(d Deps, k workloadKind) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "metric",
		Short: "List and read the metrics of " + k.a(),
		Long: "The metrics RMIA Observe keeps of " + k.a() + ", those its page in the console charts. A metric is\n" +
			"named by its identifier; no query of your own can be run.",
		Example: "  " + k.path + " metric list\n  " + k.path + " metric show <name> --metric <metric>",
	}
	cmd.AddCommand(newMetricListCommand(d, k), newMetricShowCommand(d, k))
	return cmd
}

func newMetricListCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the metrics kept of " + k.a(),
		Long: k.longOf("Lists the metrics RMIA Observe keeps of "+k.a()+", with what each measures and its unit.",
			k.needs(), "nothing.", "one line per metric; with -o json, the same with their descriptions.", "",
			k.path+" metric show <name> --metric <metric>."),
		Example: "  " + k.path + " metric list",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := bounded(cmd)
			defer cancel()
			o, err := observedEnv(ctx, d, &s)
			if err != nil {
				return err
			}
			all, err := o.metricsOf(ctx, k)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, map[string]any{"kind": k.one, "metrics": all}, func() {
				tw := table(w)
				fmt.Fprintln(tw, "METRIC\tUNIT\tWHAT IT IS")
				for _, m := range all {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", m.ID, m.Unit, m.Label)
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

type point struct {
	Time  string  `json:"time"`
	Value float64 `json:"value"`
}

type summary struct {
	Of     map[string]string `json:"of,omitempty"`
	Min    float64           `json:"min"`
	Max    float64           `json:"max"`
	Mean   float64           `json:"mean"`
	Last   float64           `json:"last"`
	Points []point           `json:"points"`
}

type metricAnswer struct {
	about
	Metric      string    `json:"metric"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	Unit        string    `json:"unit"`
	Step        string    `json:"step"`
	Series      []summary `json:"series"`
	Note        string    `json:"note,omitempty"`
}

func rounded(v float64) float64 {
	if v == 0 || math.Abs(v) >= 1e12 {
		return v
	}
	scale := math.Pow(10, 5-math.Ceil(math.Log10(math.Abs(v))))
	if scale < 1 {
		scale = 1
	}
	return math.Round(v*scale) / scale
}

// summarized gives the bounds of a line over the period, and its average in each step.
func summarized(s series, step time.Duration) summary {
	last := s.samples[len(s.samples)-1].value
	sum := summary{Min: last, Max: last, Last: rounded(last)}
	total := 0.0
	var bucket, count int64
	inBucket := 0.0
	flush := func() {
		if count > 0 {
			sum.Points = append(sum.Points, point{Time: atMillis(bucket * 1000), Value: rounded(inBucket / float64(count))})
		}
		count, inBucket = 0, 0
	}
	width := int64(step / time.Second)
	for _, at := range s.samples {
		total += at.value
		sum.Min, sum.Max = min(sum.Min, at.value), max(sum.Max, at.value)
		if start := at.at - at.at%width; start != bucket {
			flush()
			bucket = start
		}
		inBucket += at.value
		count++
	}
	flush()
	sum.Min, sum.Max, sum.Mean = rounded(sum.Min), rounded(sum.Max), rounded(total/float64(len(s.samples)))
	for name, value := range s.labels {
		if name != "service_instance_id" && value != "" {
			if sum.Of == nil {
				sum.Of = map[string]string{}
			}
			sum.Of[name] = value
		}
	}
	return sum
}

// stepOf is the step asked, or the one that gives usualPoints points.
func stepFor(asked time.Duration, window time.Duration) (time.Duration, error) {
	if asked == 0 {
		return max((window / usualPoints).Round(time.Minute), time.Minute), nil
	}
	if asked < 10*time.Second || asked%time.Second != 0 {
		return 0, errors.New("--step is a whole number of seconds, 10s at least")
	}
	if window/asked > mostPoints {
		return 0, fmt.Errorf("--step gives more than %d points: take %s or more for this period", mostPoints, (window/mostPoints + time.Second).Truncate(time.Second))
	}
	return asked, nil
}

func newMetricShowCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	var id string
	var step time.Duration
	p := period{usual: defaultWindow}
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Read a metric of " + k.a() + " over a period",
		Long: k.longOf("Reads one metric of "+k.a()+": for each line of its chart, such as a route or an address, the\n"+
			"lowest, the highest, the average and the last value of the period, and its average in each step.",
			k.needs(), "nothing.", "one line per line of the chart; with -o json, the same with the value of each step.", "", ""),
		Example: "  " + k.path + " metric show <name> --metric <metric>\n  " + k.path + " metric show <name> --metric <metric> --since 1h --step 1m",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, to, err := p.window()
			if err != nil {
				return err
			}
			width, err := stepFor(step, to.Sub(from))
			if err != nil {
				return err
			}
			ctx, cancel := bounded(cmd)
			defer cancel()
			o, err := k.observe(ctx, d, &s, args[0])
			if err != nil {
				return err
			}
			all, err := o.metricsOf(ctx, k)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(all, func(m metric) bool { return m.ID == id })
			if i < 0 {
				return fmt.Errorf("no metric %q: list them with %s metric list", id, k.path)
			}
			answer, err := o.readMetric(ctx, all[i], from, to, width)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				fmt.Fprintf(w, "%s, in %s\n", answer.Label, answer.Unit)
				if answer.Note != "" {
					fmt.Fprintln(w, answer.Note)
				}
				if len(answer.Series) == 0 {
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "OF\tMIN\tMAX\tMEAN\tLAST")
				for _, one := range answer.Series {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", orDash(labelsShown(one.Of)), plainNumber(one.Min), plainNumber(one.Max), plainNumber(one.Mean), plainNumber(one.Last))
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	p.bind(cmd)
	cmd.Flags().StringVar(&id, "metric", "", "the metric, by its identifier as metric list gives it (required)")
	_ = cmd.MarkFlagRequired("metric")
	cmd.Flags().DurationVar(&step, "step", 0, fmt.Sprintf("the time between two values, such as 1m (default the period in %d)", usualPoints))
	out.bind(cmd)
	return cmd
}

func labelsShown(labels map[string]string) string {
	shown := make([]string, 0, len(labels))
	for name, value := range labels {
		shown = append(shown, name+"="+value)
	}
	sort.Strings(shown)
	return strings.Join(shown, " ")
}

func (o observed) readMetric(ctx context.Context, m metric, from, to time.Time, step time.Duration) (metricAnswer, error) {
	answer := metricAnswer{about: o.about(from, to), Metric: m.ID, Label: m.Label, Description: m.Description, Unit: m.Unit, Step: step.String(), Series: []summary{}}
	read, err := o.readGroup(ctx, m.group, m.ID, from, to)
	if err != nil {
		return answer, err
	}
	var lines []series
	for _, one := range read {
		if one.Error != "" {
			return answer, errors.New("RMIA Observe could not read the metric: " + one.Error)
		}
		lines = append(lines, seriesOf(one.Result)...)
		if one.Truncated {
			answer.Note = "Some lines of the chart are left out."
		}
	}
	for _, line := range lines {
		answer.Series = append(answer.Series, summarized(line, step))
	}
	sort.SliceStable(answer.Series, func(i, j int) bool { return answer.Series[i].Max > answer.Series[j].Max })
	if len(answer.Series) > mostSeries {
		answer.Note = fmt.Sprintf("The %d lines with the highest values, of %d.", mostSeries, len(answer.Series))
		answer.Series = answer.Series[:mostSeries]
	}
	if len(answer.Series) == 0 {
		answer.Note = "No value in the period: it did not run, or it does not report this metric."
	}
	return answer, nil
}

// plainNumber writes a number without an exponent, however large.
func plainNumber(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
