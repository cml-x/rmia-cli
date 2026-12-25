package cli

import (
	"strings"
	"testing"
)

func probedOrders(t *testing.T, traits, ready string, events string) *observeAPI {
	api := running(t)
	api.answers["GET https://eu.platform.rmia.io/runtime/api/view?kind=integration&name=orders&env=nabc"] =
		`{"name":"orders","application":"a1","state":{"label":"Running","signal":"green"},
		"instances":[{"name":"orders-1","label":"Running","signal":"green","ready":"` + ready + `","restarts":1}],
		"details":{"conditions":[{"type":"TraitInfo","status":"True","message":"Applied traits: ` + traits + `"}]}}`
	api.answers[viewOf(`pod-view{namespace="ntgt",name=orders-1,cluster=paris}`)] = `{"events":[` + events + `]}`
	return api
}

func TestProbesTellTheRestartsTheyCaused(t *testing.T) {
	api := probedOrders(t, "camel,health,jvm", "1/1", `
		{"type":"Warning","reason":"Unhealthy","message":"Startup probe failed: connection refused","lastTimestamp":"2026-12-23T19:30:00Z"},
		{"type":"Warning","reason":"Unhealthy","message":"Liveness probe failed: context deadline exceeded","count":6,"lastTimestamp":"2026-12-23T19:40:00Z"},
		{"type":"Normal","reason":"Killing","message":"Container integration failed liveness probe, will be restarted","lastTimestamp":"2026-12-23T19:41:00Z"}`)
	about := map[string]any{"kind": "integration", "name": "orders", "env": "nabc"}
	for _, tool := range []string{"health_check", "resource_status"} {
		var answer struct {
			Name   string  `json:"name"`
			Cause  string  `json:"cause"`
			Probes *probes `json:"probes"`
		}
		answerOf(t, api, tool, about, &answer)
		p := answer.Probes
		if p == nil || !p.Active || p.Result != "passing" || answer.Name != "orders" {
			t.Fatalf("%s: %+v", tool, answer)
		}
		if len(p.Failures) != 1 || p.Failures[0].Probe != "liveness" || p.Failures[0].Count != 6 {
			t.Errorf("%s: the refusals of a start that went well are not failures: %+v", tool, p.Failures)
		}
		if len(p.Restarts) != 1 || p.Restarts[0].Probe != "liveness" {
			t.Errorf("%s: %+v", tool, p.Restarts)
		}
		if tool == "health_check" && !strings.Contains(answer.Cause, "no longer answered its liveness check") {
			t.Errorf("cause = %s", answer.Cause)
		}
	}
}

func TestProbesOffOrFailing(t *testing.T) {
	about := map[string]any{"kind": "integration", "name": "orders", "env": "nabc"}
	var answer struct {
		Probes *probes `json:"probes"`
	}
	answerOf(t, probedOrders(t, "camel,jvm", "1/1", ""), "resource_status", about, &answer)
	if answer.Probes == nil || answer.Probes.Active || !strings.Contains(answer.Probes.Note, "apply it again") {
		t.Errorf("off: %+v", answer.Probes)
	}
	answer.Probes = nil
	answerOf(t, probedOrders(t, "health", "0/1", `{"type":"Warning","reason":"Unhealthy","message":"Startup probe failed: connection refused","lastTimestamp":"2026-12-23T19:30:00Z"}`), "resource_status", about, &answer)
	if p := answer.Probes; p == nil || p.Result != "failing" || len(p.Failures) != 1 {
		t.Errorf("failing: %+v", p)
	}
}
