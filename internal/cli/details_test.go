package cli

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// The details of an integration and of a gateway, as the console answers them.
const integrationDetails = `{"phase":"Running","replicas":"1/1 ready","readyReplicas":1,
 "source":{"kind":"git","name":"orders","url":"","refKind":"tag","ref":"v1.0.0"},
 "dependencies":["camel:micrometer","mvn:io.quarkus:quarkus-logging-json"],
 "conditions":[
  {"type":"Ready","status":"True","reason":"DeploymentReady","message":"1/1 ready replicas","signal":"green"},
  {"type":"BuilderTraitInfo","status":"True","reason":"TraitConfiguration","message":"request-cpu is deprecated; limit-cpu is deprecated","signal":"orange"},
  {"type":"ExposureAvailable","status":"False","reason":"IngressNotAvailable","message":"explicitly disabled","signal":"red"}],
 "build":{"label":"Deployed","signal":"green","duration":"1m18s","error":null,
  "steps":[{"id":"apply","label":"Apply","state":"done"},{"id":"builder","label":"Build","state":"done"}]},
 "service":{"type":"ClusterIP","clusterIP":"10.43.91.1","externalIP":null}}`

const gatewayDetails = `{"status":{"ok":true,"message":"Programmed"},"domains":["a.example","b.example"],
 "listeners":[{"name":"http","protocol":"HTTP","port":80,"problem":null},{"name":"tls","protocol":"TLS","port":8443,"problem":null}],
 "ready":{"status":"True","reason":"Ready","message":"2 of 2 brokers accept connections","since":"2026-12-13T21:56:34Z"}}`

func detailsOf(t *testing.T, raw string, verbose bool) string {
	t.Helper()
	var out bytes.Buffer
	printDetails(&out, []byte(raw), verbose, "rmia integration status orders --verbose")
	return squeezed(out.String())
}

// squeezed is the text with each run of spaces as one, so that the tests do not hang on the
// widths of the columns.
func squeezed(text string) string { return spaces.ReplaceAllString(text, " ") }

var spaces = regexp.MustCompile(` +`)

func TestDetailsReadInTheOrderOfThePageWithoutTheDiagnosis(t *testing.T) {
	out := detailsOf(t, integrationDetails, false)
	mustSay(t, out,
		" phase ", " replicas ", "ref kind tag ·",
		"3, 1 warning(s), 1 not met; rmia integration status orders --verbose shows them",
		"build Deployed (green)", "steps 2, shown with --verbose", "type ClusterIP · cluster IP 10.43.91.1")
	if strings.Index(out, "phase") > strings.Index(out, "replicas") {
		t.Errorf("the order of the page is lost:\n%s", out)
	}
	for _, hidden := range []string{"ready replicas", "camel:micrometer", "Conditions", "{", "external IP"} {
		if strings.Contains(out, hidden) {
			t.Errorf("shows %q without --verbose:\n%s", hidden, out)
		}
	}
}

func TestVerboseDetailsShowTheConditionsOneByOne(t *testing.T) {
	out := detailsOf(t, integrationDetails, true)
	mustSay(t, out,
		"ready replicas", "camel:micrometer", "mvn:io.quarkus:quarkus-logging-json",
		"\nConditions\n", "BuilderTraitInfo (orange) True · TraitConfiguration",
		" request-cpu is deprecated\n limit-cpu is deprecated",
		"ExposureAvailable (red) False · IngressNotAvailable", "ID", "builder")
	if strings.Index(out, "Conditions") < strings.Index(out, "build ") {
		t.Errorf("the conditions come before the details:\n%s", out)
	}
}

func TestDetailsShowListsAsTablesAndStatesAsTheConsole(t *testing.T) {
	out := detailsOf(t, gatewayDetails, false)
	mustSay(t, out,
		"status Programmed (green)", "domains a.example\n b.example",
		"NAME PROTOCOL PORT", "tls TLS 8443",
		"True (green) · Ready: 2 of 2 brokers accept connections (since 2026-12-13T21:56:34Z)")
	if strings.Contains(out, "PROBLEM") {
		t.Errorf("an empty column is shown:\n%s", out)
	}
}

func TestKeysAreWrittenAsWords(t *testing.T) {
	for key, want := range map[string]string{"keepMessagesFor": "keep messages for", "clusterIP": "cluster IP", "phase": "phase", "lbId": "lb id"} {
		if got := words(key); got != want {
			t.Errorf("words(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestDetailsLeaveOutEmptyFields(t *testing.T) {
	out := detailsOf(t, `{"source":{"kind":"inline","name":"orders.yaml","url":"","refKind":"","ref":""}}`, false)
	mustSay(t, out, "source kind inline · name orders.yaml\n")
	if strings.Contains(out, "url") || strings.Contains(out, "ref") {
		t.Errorf("empty fields are shown:\n%s", out)
	}
}

// A stack trace that a log written as JSON leaves in a message: its line breaks are text.
const stackMessage = `container integration stopped (exit code 1): Failed to start route\n\tat org.apache.camel.Service.start(Service.java:12)\n\tat org.apache.camel.Main.run(Main.java:3)\…`

func TestMessagesOfThePlatformAreSplitIntoTheirLines(t *testing.T) {
	lines := messageLines(stackMessage + "; second sentence")
	want := []string{
		"container integration stopped (exit code 1): Failed to start route",
		"    at org.apache.camel.Service.start(Service.java:12)",
		"    at org.apache.camel.Main.run(Main.java:3)…",
		"second sentence",
	}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("messageLines = %q, want %q", lines, want)
	}
	short := shortLine(stackMessage, 60)
	if len([]rune(short)) != 60 || strings.Contains(short, `\n`) || !strings.HasSuffix(short, "…") {
		t.Errorf("shortLine = %q", short)
	}
}

func TestVerboseConditionsAreAligned(t *testing.T) {
	var out bytes.Buffer
	printDetails(&out, []byte(`{"conditions":[
		{"type":"Ready","status":"False","reason":"Error","message":"stopped","signal":"red"},
		{"type":"LoggingTraitInfo","status":"True","reason":"TraitConfiguration","message":"deprecated","signal":"orange"}]}`), true, "")
	var columns []int
	for _, line := range strings.Split(out.String(), "\n") {
		if i := strings.Index(line, "   True"); i > 0 {
			columns = append(columns, i)
		}
		if i := strings.Index(line, "   False"); i > 0 {
			columns = append(columns, i)
		}
	}
	if len(columns) != 2 || columns[0] != columns[1] {
		t.Errorf("the states of the conditions are not aligned:\n%s", out.String())
	}
}
