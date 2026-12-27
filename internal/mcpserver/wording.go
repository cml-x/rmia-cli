package mcpserver

import (
	"regexp"
	"strings"
)

// The answers and the helps of the commands are written for a terminal. A tool says them in its
// own words: a command of rmia is named by the tool that runs it, an option by the argument of
// the tool that gives it, and a caller of the hosted server, who has no rmia login, set-bu nor
// set-env, is not sent there.

// command is a command of rmia as a tool runs it: the tool and the member of the tool.
type command struct {
	tool   *tool
	member *member
}

// commands are the commands the tools of a server run, by their path without rmia.
type commands map[string]command

// mention is a command named in a text, at the offset of its name.
type mention struct {
	at  int
	cmd command
}

// optionWord is an option of a command as an answer names it, such as --business-unit.
var optionWord = regexp.MustCompile(`--[a-z][a-z0-9-]*`)

// hostedAdvice is what the CLI says that a caller of the hosted server cannot do, and what it
// can do instead.
var hostedAdvice = strings.NewReplacer(
	"run rmia set-bu <business unit>, or give ", "give ",
	"run rmia set-bu <business unit>, give ", "give ",
	"run rmia set-env <environment>, or give ", "give ",
	"choose one with rmia set-bu <business unit>", "give business_unit on each call",
	"choose one with rmia set-env <environment>", "give env on each call",
	" (default the one of rmia set-bu)", "",
	" (default the one of rmia set-env)", "",
	" The environment of rmia set-env is marked with *.", "",
	", and\nkeeps the list in ~/.rmia/config.json. The one the commands act in is marked with *.", ".",
	" Needs rmia login.", "",
	" The business unit becomes the one the commands act in with --use, or when\nnone was chosen yet.", "",
	"; with --use, it becomes the one of set-env", "",
)

// reworded says an answer or a help of a command in the words of the tool. An option is read
// with the command named before it on its line, or else with the tool.
func (t *tool) reworded(text string) string {
	if t.hosted {
		text = hostedAdvice.Replace(text)
	}
	text, mentions := t.commands.named(text)
	var out strings.Builder
	last := 0
	for _, span := range optionWord.FindAllStringIndex(text, -1) {
		out.WriteString(text[last:span[0]])
		out.WriteString(t.optionName(text, mentions, span[0], text[span[0]+2:span[1]]))
		last = span[1]
	}
	out.WriteString(text[last:])
	return out.String()
}

// optionName names an option at an offset of a text: by the command named before it on its
// line, or else by the tool; an option neither has stays as it is.
func (t *tool) optionName(text string, mentions []mention, at int, flag string) string {
	if m, found := mentionBefore(text, mentions, at); found {
		if name, known := optionOf(m.cmd.member, flag); known {
			return name
		}
	}
	for _, m := range t.members {
		if name, known := optionOf(m, flag); known {
			return name
		}
	}
	return "--" + flag
}

// optionOf gives the argument of a tool that stands for an option of its command.
func optionOf(m *member, flag string) (string, bool) {
	for _, p := range m.flags {
		if p.flag == flag {
			return p.name, true
		}
	}
	if m.settings && (flag == "file" || flag == "set") {
		return settingsProperty, true
	}
	return "", false
}

// mentionBefore gives the last command named before an offset, on the same line.
func mentionBefore(text string, mentions []mention, at int) (mention, bool) {
	line := strings.LastIndexByte(text[:at], '\n')
	for i := len(mentions) - 1; i >= 0; i-- {
		if mentions[i].at < at {
			return mentions[i], mentions[i].at > line
		}
	}
	return mention{}, false
}

// helpField is a line of the fields of a help, such as "Needs:    rmia login.".
var helpField = regexp.MustCompile(`^(Needs|Writes|Prints|Again|Next):(\s+)(.*)$`)

// hostedNeeds are the needs a caller of the hosted server meets on every call.
var hostedNeeds = map[string]bool{"rmia login": true, "rmia set-bu": true, "rmia set-env": true}

// help says the help of a command in the words of the tool. A tool always asks for JSON, so the
// output it prints is the one of -o json.
func (t *tool) help(text string) string {
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if parts := helpField.FindStringSubmatch(line); parts != nil {
			value, keep := t.fieldValue(parts[1], parts[3])
			if !keep {
				continue
			}
			line = parts[1] + ":" + parts[2] + value
		}
		kept = append(kept, line)
	}
	return t.reworded(strings.Join(kept, "\n"))
}

// fieldValue gives the value of a field of the help as the tool says it, or keep false when the
// field does not hold for the tool.
func (t *tool) fieldValue(field, value string) (string, bool) {
	switch {
	case field == "Prints" && t.printsJSON():
		if _, json, found := strings.Cut(value, "with -o json, "); found {
			return json, true
		}
	case !t.hosted:
	case field == "Needs":
		return hostedNeedsOf(value)
	case field == "Next" && (strings.Contains(value, "rmia set-bu") || strings.Contains(value, "rmia set-env")):
		return "", false
	case field == "Writes" && strings.Contains(value, "~/.rmia/"):
		return "", false
	}
	return value, true
}

// hostedNeedsOf keeps the needs a caller of the hosted server meets by the arguments of a call.
func hostedNeedsOf(value string) (string, bool) {
	value = strings.NewReplacer("rmia set-bu or ", "", "rmia set-env or ", "").Replace(value)
	end := ""
	if strings.HasSuffix(value, ".") {
		value, end = strings.TrimSuffix(value, "."), "."
	}
	var kept []string
	for _, need := range strings.Split(value, "; ") {
		if need = strings.TrimSpace(need); !hostedNeeds[need] {
			kept = append(kept, need)
		}
	}
	if len(kept) == 0 {
		return "", false
	}
	return strings.Join(kept, "; ") + end, true
}

// printsJSON tells a tool whose commands all print JSON when the tool calls them.
func (t *tool) printsJSON() bool {
	for _, m := range t.members {
		if !m.jsonOutput {
			return false
		}
	}
	return len(t.members) > 0
}

// named names by its tool each command of rmia a tool of the server runs, with the values of its
// arguments: rmia integration apply orders is resource_apply (kind integration, name orders).
func (c commands) named(text string) (string, []mention) {
	var out strings.Builder
	var mentions []mention
	for {
		at := strings.Index(text, "rmia")
		if at < 0 || len(c) == 0 {
			out.WriteString(text)
			return out.String(), mentions
		}
		out.WriteString(text[:at])
		rest := text[at+len("rmia"):]
		cmd, used, found := c.longest(rest)
		if !found || (at > 0 && inWord(text[at-1])) {
			out.WriteString("rmia")
			text = rest
			continue
		}
		rest = rest[used:]
		var values []string
		if cmd.tool.kinds != "" && cmd.member.value != cmd.tool.usual {
			values = append(values, kindProperty+" "+cmd.member.value)
		}
		for _, a := range cmd.tool.args {
			value, after, found := argument(rest)
			if !found {
				break
			}
			values = append(values, a.Name+" "+value)
			rest = after
		}
		mentions = append(mentions, mention{at: out.Len(), cmd: cmd})
		out.WriteString(cmd.tool.name)
		if len(values) > 0 {
			out.WriteString(" (" + strings.Join(values, ", ") + ")")
		}
		text = rest
	}
}

// longest finds the longest path of a command that text starts with, after a space, and the
// length of text it takes. The words of the path may be cut by the end of a line.
func (c commands) longest(text string) (command, int, bool) {
	var best command
	var path []string
	used, found := 0, false
	at := 0
	for {
		start := at
		for start < len(text) && (text[start] == ' ' || text[start] == '\n') {
			start++
		}
		if start == at {
			return best, used, found
		}
		end := start
		for end < len(text) && (text[end] >= 'a' && text[end] <= 'z' || text[end] >= '0' && text[end] <= '9' || text[end] == '-') {
			end++
		}
		if end == start {
			return best, used, found
		}
		path = append(path, text[start:end])
		if cmd, ok := c[strings.Join(path, " ")]; ok {
			best, used, found = cmd, end, true
		}
		at = end
	}
}

// prose are the words that follow a command in a sentence and are not the value of an argument.
var prose = setOf(strings.Fields("a an and are as by do does first for from if in is it its of on or the then to when which with"))

// argument reads the value of an argument after a command: a word, or a placeholder such as
// <name>. A trailing punctuation mark is not part of it.
func argument(text string) (value, rest string, found bool) {
	if !strings.HasPrefix(text, " ") {
		return "", text, false
	}
	word := text[1:]
	if strings.HasPrefix(word, "<") {
		end := strings.Index(word, ">")
		if end < 0 {
			return "", text, false
		}
		return word[:end+1], word[end+1:], true
	}
	end := strings.IndexAny(word, " \n\t")
	if end < 0 {
		end = len(word)
	}
	value = strings.TrimRight(word[:end], ".,;:)'\"`")
	if value == "" || strings.HasPrefix(value, "-") || prose[value] {
		return "", text, false
	}
	return value, word[len(value):], true
}

// inWord tells a character that makes rmia part of a longer word or path, as in ~/.rmia.
func inWord(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.IndexByte("-_./", b) >= 0
}
