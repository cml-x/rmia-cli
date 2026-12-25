package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// probes tells whether the cluster checks an integration, and what its checks gave.
type probes struct {
	Active bool `json:"active"`
	// Result is passing or failing, from the instances as they are now.
	Result   string       `json:"result,omitempty"`
	Failures []probeEvent `json:"failures,omitempty"`
	Restarts []probeEvent `json:"restarts,omitempty"`
	Note     string       `json:"note,omitempty"`
}

type probeEvent struct {
	Probe    string `json:"probe"`
	Instance string `json:"instance"`
	Time     string `json:"time"`
	Count    int    `json:"count"`
	Message  string `json:"message,omitempty"`
}

var (
	probeFailed    = regexp.MustCompile(`^(Liveness|Readiness|Startup) probe (?:failed|errored)`)
	probeRestarted = regexp.MustCompile(`failed (liveness|startup) probe`)
)

// probesActive reads the traits the operator applied; known is false when it did not say.
func (v view) probesActive() (active, known bool) {
	var details struct {
		Conditions []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"conditions"`
	}
	if json.Unmarshal(v.Details, &details) != nil {
		return false, false
	}
	for _, c := range details.Conditions {
		if applied, ok := strings.CutPrefix(c.Message, "Applied traits: "); ok && c.Type == "TraitInfo" {
			return slices.Contains(strings.Split(applied, ","), "health"), true
		}
	}
	return false, false
}

// readProbes gives nil for an object that is not an integration, or not deployed.
func (k workloadKind) readProbes(ctx context.Context, t target, v view) *probes {
	active, known := v.probesActive()
	if k.path != integrationKind.path || !known {
		return nil
	}
	if !active {
		return &probes{Note: "Nothing checks this integration: when it hangs, it is not restarted. It was deployed before every integration had its checks: apply it again to have them."}
	}
	p := &probes{Active: true, Result: "passing"}
	well := map[string]bool{}
	for _, i := range v.Instances {
		ready, total, _ := strings.Cut(fmt.Sprint(i.Ready), "/")
		well[i.Name] = ready == total
		if !well[i.Name] {
			p.Result = "failing"
		}
	}
	if len(v.Instances) == 0 {
		p.Result = ""
		return p
	}
	instances, notes := instancesOf(ctx, t, []envObject{{kind: k.part(), name: v.Name, app: v.Application}})
	p.Note = strings.Join(notes, " ")
	for _, instance := range instances {
		ready, shown := well[instance.name]
		if !shown {
			continue
		}
		for _, e := range instance.Events {
			event := probeEvent{Instance: instance.name, Time: orDefault(e.LastTimestamp, orDefault(e.EventTime, e.FirstTimestamp)), Count: max(e.Count, 1)}
			if m := probeRestarted.FindStringSubmatch(e.Message); m != nil && e.Reason == "Killing" {
				event.Probe = m[1]
				p.Restarts = append(p.Restarts, event)
			} else if m := probeFailed.FindStringSubmatch(e.Message); m != nil {
				event.Probe, event.Message = strings.ToLower(m[1]), cut(masked(e.Message), 300)
				// Refused until the integration has started: that is what this check waits for.
				if event.Probe == "startup" && ready {
					continue
				}
				p.Failures = append(p.Failures, event)
			}
		}
	}
	latest := func(a, b probeEvent) int { return strings.Compare(b.Time, a.Time) }
	slices.SortStableFunc(p.Failures, latest)
	slices.SortStableFunc(p.Restarts, latest)
	return p
}

// restartCause says which check had an instance restarted, or nothing.
func (p *probes) restartCause(instance string) string {
	if p == nil {
		return ""
	}
	for _, r := range p.Restarts {
		if r.Instance == instance {
			return fmt.Sprintf(": it no longer answered its %s check", r.Probe)
		}
	}
	return ""
}

func (p *probes) print(w io.Writer) {
	if p == nil {
		return
	}
	switch {
	case !p.Active:
		fmt.Fprintf(w, "  checks        %s\n", mark(w, "orange", "Off"))
	case p.Result == "failing":
		fmt.Fprintf(w, "  checks        %s\n", mark(w, "orange", "Failing"))
	case p.Result == "passing":
		fmt.Fprintf(w, "  checks        %s\n", mark(w, "green", "Passing"))
	default:
		fmt.Fprintln(w, "  checks        On")
	}
	for _, r := range p.Restarts {
		fmt.Fprintf(w, "  restarted     %s by its %s check, %s\n", r.Instance, r.Probe, r.Time)
	}
	for _, f := range p.Failures {
		fmt.Fprintf(w, "  check failed  %d × %s, last %s: %s\n", f.Count, f.Instance, f.Time, shortLine(f.Message, 140))
	}
	if p.Note != "" {
		fmt.Fprintf(w, "  %s\n", p.Note)
	}
}

// with adds the checks to the answer of the console, whose other keys stay as they are.
func (p *probes) with(raw json.RawMessage) json.RawMessage {
	text := strings.TrimSpace(string(raw))
	added, err := json.Marshal(p)
	if p == nil || err != nil || !strings.HasSuffix(text, "}") || text == "{}" {
		return raw
	}
	return json.RawMessage(strings.TrimSuffix(text, "}") + `,"probes":` + string(added) + "}")
}

func aboutProbes(k workloadKind) string {
	if k.path != integrationKind.path {
		return ""
	}
	return "\n\nThe health checks (probes) say whether the platform checks the integration, whether the checks\n" +
		"pass, and the restarts they caused, which the cluster keeps for about an hour."
}
