package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// A detail of a reading, as the console gave it: an object keeps the order of its keys, so that
// the details read in the order of the page.
type detail struct {
	keys   []string
	fields map[string]*detail
	items  []*detail
	value  any // a string, a json.Number, a bool or nil
	isObj  bool
	isList bool
}

func parseDetail(raw []byte) (*detail, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return readDetail(dec)
}

func readDetail(dec *json.Decoder) (*detail, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			d := &detail{isObj: true, fields: map[string]*detail{}}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key := keyTok.(string)
				value, err := readDetail(dec)
				if err != nil {
					return nil, err
				}
				if _, seen := d.fields[key]; !seen {
					d.keys = append(d.keys, key)
				}
				d.fields[key] = value
			}
			_, err := dec.Token()
			return d, err
		}
		d := &detail{isList: true}
		for dec.More() {
			item, err := readDetail(dec)
			if err != nil {
				return nil, err
			}
			d.items = append(d.items, item)
		}
		_, err := dec.Token()
		return d, err
	}
	return &detail{value: tok}, nil
}

func (d *detail) field(key string) *detail {
	if d == nil || !d.isObj {
		return nil
	}
	return d.fields[key]
}

func (d *detail) text() string {
	if d == nil {
		return ""
	}
	switch v := d.value.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		if v {
			return "yes"
		}
		return "no"
	}
	return ""
}

func (d *detail) empty() bool {
	switch {
	case d == nil:
		return true
	case d.isObj:
		return len(d.keys) == 0
	case d.isList:
		return len(d.items) == 0
	}
	return d.value == nil || d.value == ""
}

func (d *detail) scalar() bool { return d != nil && !d.isObj && !d.isList }

// verboseOnly are the details that tell how the platform got there rather than what is: shown
// with --verbose.
var verboseOnly = map[string]bool{
	"conditions": true, "camelProperties": true, "dependencies": true, "buildKit": true,
	"image": true, "labelPolicies": true, "readyReplicas": true, "sources": true, "clusterId": true,
}

var wordStart = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// words writes a key of the platform as words: keepMessagesFor is keep messages for, clusterIP
// is cluster IP.
func words(key string) string {
	parts := strings.Fields(wordStart.ReplaceAllString(key, "$1 $2"))
	for i, p := range parts {
		if len(p) > 1 && strings.ToUpper(p) == p {
			continue
		}
		parts[i] = strings.ToLower(p)
	}
	return strings.Join(parts, " ")
}

// isCondition tells an object that says whether something holds, as Kubernetes conditions do.
func isCondition(d *detail) bool {
	return d.isObj && d.field("status").scalar() && (d.field("reason") != nil || d.field("message") != nil)
}

func conditionSignal(d *detail) string {
	if s := d.field("signal").text(); s != "" {
		return s
	}
	switch d.field("status").text() {
	case "True":
		return "green"
	case "False":
		return "red"
	}
	return "gray"
}

// inline writes a detail on one line, when it can be read there.
func inline(w io.Writer, d *detail) (string, bool) {
	switch {
	case d == nil || (d.scalar() && d.value == nil):
		return "-", true
	case d.scalar():
		return orDash(d.text()), true
	case d.isList && len(d.items) == 0:
		return "none", true
	case d.isObj && len(d.keys) == 0:
		return "-", true
	case isCondition(d):
		line := mark(w, conditionSignal(d), d.field("status").text())
		if r := d.field("reason").text(); r != "" {
			line += " · " + r
		}
		if m := d.field("message").text(); m != "" {
			line += ": " + m
		}
		if s := d.field("since").text(); s != "" {
			line += " (since " + s + ")"
		}
		return line, true
	case d.isObj && d.field("ok") != nil && d.field("message") != nil && len(d.keys) == 2:
		signal := "red"
		if d.field("ok").text() == "yes" {
			signal = "green"
		}
		return mark(w, signal, d.field("message").text()), true
	case d.isObj:
		parts := make([]string, 0, len(d.keys))
		for _, k := range d.keys {
			f := d.fields[k]
			if !f.scalar() {
				return "", false
			}
			if f.empty() {
				continue
			}
			parts = append(parts, words(k)+" "+f.text())
		}
		line := strings.Join(parts, " · ")
		return line, len(line) <= 80
	}
	for _, item := range d.items {
		if !item.scalar() {
			return "", false
		}
	}
	return "", false
}

// printDetails writes the details of a reading: one line each where it can, lists one item a
// line, lists of objects as tables, objects as indented blocks.
func printDetails(w io.Writer, raw json.RawMessage, verbose bool, hint string) {
	root, err := parseDetail(raw)
	if err != nil || root == nil || !root.isObj || len(root.keys) == 0 {
		return
	}
	width := 0
	for _, k := range root.keys {
		width = max(width, len(words(k)))
	}
	fmt.Fprintln(w, "\nDetails")
	for _, k := range root.keys {
		d := root.fields[k]
		if k == "conditions" && d.isList {
			if verbose {
				defer printConditions(w, d)
			} else {
				fmt.Fprintf(w, "  %-*s  %s\n", width, words(k), conditionsSummary(d, hint))
			}
			continue
		}
		if verboseOnly[k] && !verbose {
			continue
		}
		printDetail(w, words(k), d, width, "  ", verbose)
	}
}

func printDetail(w io.Writer, label string, d *detail, width int, indent string, verbose bool) {
	if line, ok := inline(w, d); ok {
		fmt.Fprintf(w, "%s%-*s  %s\n", indent, width, label, line)
		return
	}
	switch {
	case d.isList && allScalar(d.items):
		for i, item := range d.items {
			name := label
			if i > 0 {
				name = ""
			}
			fmt.Fprintf(w, "%s%-*s  %s\n", indent, width, name, orDash(item.text()))
		}
	case d.isList:
		fmt.Fprintf(w, "%s%s\n", indent, label)
		printTable(w, d.items, indent+"  ")
	default:
		head := label
		if s := d.field("signal").text(); s != "" && d.field("label") != nil {
			head = fmt.Sprintf("%-*s  %s", width, label, mark(w, s, d.field("label").text()))
		}
		fmt.Fprintf(w, "%s%s\n", indent, head)
		inner := 0
		for _, k := range d.keys {
			inner = max(inner, len(words(k)))
		}
		for _, k := range d.keys {
			f := d.fields[k]
			if k == "signal" || k == "label" || f.empty() {
				continue
			}
			if f.isList && !allScalar(f.items) && !verbose {
				fmt.Fprintf(w, "%s  %-*s  %d, shown with --verbose\n", indent, inner, words(k), len(f.items))
				continue
			}
			printDetail(w, words(k), f, inner, indent+"  ", verbose)
		}
	}
}

func allScalar(items []*detail) bool {
	for _, item := range items {
		if !item.scalar() {
			return false
		}
	}
	return true
}

// printTable writes a list of objects as a table: a column per key that holds something, the
// state of the console in one column.
func printTable(w io.Writer, items []*detail, indent string) {
	var columns []string
	seen := map[string]bool{}
	for _, item := range items {
		if !item.isObj {
			continue
		}
		for _, k := range item.keys {
			if !seen[k] && !item.fields[k].empty() {
				seen[k] = true
				columns = append(columns, k)
			}
		}
	}
	state := seen["signal"]
	var shown []string
	for _, k := range columns {
		if state && (k == "signal" || k == "label") {
			continue
		}
		shown = append(shown, k)
	}
	tw := table(w)
	head := make([]string, 0, len(shown)+1)
	if state {
		head = append(head, "STATE")
	}
	for _, k := range shown {
		head = append(head, strings.ToUpper(words(k)))
	}
	fmt.Fprintln(tw, indent+strings.Join(head, "\t"))
	for _, item := range items {
		cells := make([]string, 0, len(head))
		if state {
			cells = append(cells, mark(w, item.field("signal").text(), firstText(item.field("label").text(), item.field("state").text())))
		}
		for _, k := range shown {
			line, ok := inline(w, item.field(k))
			if !ok {
				data, _ := json.Marshal(asValue(item.field(k)))
				line = string(data)
			}
			cells = append(cells, line)
		}
		fmt.Fprintln(tw, indent+strings.Join(cells, "\t"))
	}
	tw.Flush()
}

func firstText(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// asValue is a detail as a value encoding/json writes.
func asValue(d *detail) any {
	switch {
	case d == nil:
		return nil
	case d.isObj:
		m := map[string]any{}
		for _, k := range d.keys {
			m[k] = asValue(d.fields[k])
		}
		return m
	case d.isList:
		l := make([]any, len(d.items))
		for i, item := range d.items {
			l[i] = asValue(item)
		}
		return l
	}
	return d.value
}

func conditionsSummary(conditions *detail, hint string) string {
	var warnings, failing int
	for _, c := range conditions.items {
		switch conditionSignal(c) {
		case "orange":
			warnings++
		case "red":
			failing++
		}
	}
	line := fmt.Sprintf("%d", len(conditions.items))
	if warnings > 0 {
		line += fmt.Sprintf(", %d warning(s)", warnings)
	}
	if failing > 0 {
		line += fmt.Sprintf(", %d not met", failing)
	}
	return line + "; " + hint + " shows them"
}

// printConditions writes each condition with its state, then its message, one sentence a line.
func printConditions(w io.Writer, conditions *detail) {
	fmt.Fprintln(w, "\nConditions")
	heads := make([]string, len(conditions.items))
	width := 0
	for i, c := range conditions.items {
		heads[i] = mark(w, conditionSignal(c), c.field("type").text())
		width = max(width, visibleLen(heads[i]))
	}
	for i, c := range conditions.items {
		status := c.field("status").text()
		if r := c.field("reason").text(); r != "" {
			status += " · " + r
		}
		fmt.Fprintf(w, "  %s%s   %s\n", heads[i], strings.Repeat(" ", width-visibleLen(heads[i])), status)
		for _, sentence := range messageLines(c.field("message").text()) {
			fmt.Fprintf(w, "      %s\n", sentence)
		}
	}
}

var colourCodes = regexp.MustCompile("\x1b\\[[0-9;]*m")

func visibleLen(text string) int {
	return len([]rune(colourCodes.ReplaceAllString(text, "")))
}

// escapedBreaks are the line breaks a log written as JSON leaves in a message: \n and \t as text.
var escapedBreaks = strings.NewReplacer(`\r\n`, "\n", `\n`, "\n", `\t`, "    ", `\…`, "…")

// messageLines splits a message of the platform into the lines it was written in: its sentences
// joined by "; ", and the lines of a stack trace.
func messageLines(message string) []string {
	var lines []string
	for _, part := range strings.Split(escapedBreaks.Replace(message), "\n") {
		for _, sentence := range strings.Split(part, "; ") {
			if sentence = strings.TrimRight(sentence, " "); strings.TrimSpace(sentence) != "" {
				lines = append(lines, sentence)
			}
		}
	}
	return lines
}

// shortLine writes a message on one line of at most limit characters.
func shortLine(message string, limit int) string {
	flat := strings.Join(strings.Fields(escapedBreaks.Replace(message)), " ")
	if runes := []rune(flat); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return flat
}
