// Package mcpserver serves commands of rmia as MCP tools. A tool is one command: its input is
// built from the arguments and the options of the command, its description is the help, and a
// call runs the command in this process, so that the tools never drift from the CLI.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Kind says what a tool does to the platform, for the hints a client shows before a call.
type Kind int

const (
	Read Kind = iota
	Write
	Destructive
)

// Arg names a positional argument of a command.
type Arg struct{ Name, Description string }

// Entry exposes one command, given by its path without rmia, such as "service status".
type Entry struct {
	Command string
	Kind    Kind
	Args    []Arg
}

// Name is the name of the tool: the path of the command, joined by underscores.
func (e Entry) Name() string { return strings.Join(strings.Fields(e.Command), "_") }

// Root builds the command tree of rmia, writing what the commands print to out. It is called
// once per tool call: a cobra command keeps the options of its last run.
type Root func(out io.Writer) *cobra.Command

const instructions = `These tools are commands of the rmia CLI of RMIA Platform: service_status is rmia service status. They act with the rights of the user signed in on this machine, and what they create is what the console shows.

Call whoami first: it gives the business unit and the environment the other tools act in. business_unit and env change them for one call. If it answers "not signed in", ask the user to run rmia login in a terminal.

A state has a label and a signal: green ready, orange not ready, red failed, gray deploying or not activated. A change is written first (service_set, capacity_enable) and reaches the cluster with the apply tool of the part. Ask the user before a tool that takes something down or removes it.`

const (
	settingsProperty    = "settings"
	settingsDescription = "the settings as a JSON object, with the fields of the form in the console"
)

// New builds a server with one tool per entry.
func New(version string, root Root, entries []Entry) (*mcp.Server, error) {
	if version == "" {
		version = "dev"
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: "rmia", Title: "RMIA Platform", Version: version},
		&mcp.ServerOptions{Instructions: instructions},
	)
	tree := root(io.Discard)
	for _, e := range entries {
		t, err := newTool(tree, e)
		if err != nil {
			return nil, err
		}
		server.AddTool(t.definition(), t.handler(root))
	}
	return server, nil
}

// ServeStdio serves over the standard input and output until the client leaves.
func ServeStdio(ctx context.Context, server *mcp.Server) error {
	return server.Run(ctx, &mcp.StdioTransport{})
}

type property struct {
	name, flag, kind, description string
	required                      bool
}

type tool struct {
	entry      Entry
	short      string
	long       string
	path       []string
	flags      []property
	settings   bool
	jsonOutput bool
}

func newTool(tree *cobra.Command, e Entry) (*tool, error) {
	path := strings.Fields(e.Command)
	cmd, rest, err := tree.Find(path)
	if err != nil || len(rest) > 0 || cmd == tree || cmd.HasSubCommands() {
		return nil, fmt.Errorf("mcp tool %q: no such command", e.Command)
	}
	if want := positionals(cmd.Use); want != len(e.Args) {
		return nil, fmt.Errorf("mcp tool %q: the command takes %d arguments, the tool names %d", e.Command, want, len(e.Args))
	}
	t := &tool{entry: e, short: cmd.Short, long: cmd.Long, path: path}
	local := cmd.LocalFlags()
	t.settings = local.Lookup("file") != nil && local.Lookup("set") != nil
	t.jsonOutput = local.Lookup("output") != nil
	local.VisitAll(func(f *pflag.Flag) {
		switch {
		case f.Name == "help" || f.Name == "output":
			return
		case t.settings && (f.Name == "file" || f.Name == "set"):
			return
		}
		_, required := f.Annotations[cobra.BashCompOneRequiredFlag]
		t.flags = append(t.flags, property{
			name:        strings.ReplaceAll(f.Name, "-", "_"),
			flag:        f.Name,
			kind:        f.Value.Type(),
			description: strings.TrimSuffix(f.Usage, " (required)"),
			required:    required,
		})
	})
	return t, nil
}

// positionals counts the arguments a command takes, from its usage line.
func positionals(use string) int {
	n := 0
	for _, word := range strings.Fields(use)[1:] {
		if strings.HasPrefix(word, "<") {
			n++
		}
	}
	return n
}

func (t *tool) definition() *mcp.Tool {
	properties := map[string]any{}
	required := []string{}
	for _, a := range t.entry.Args {
		properties[a.Name] = map[string]any{"type": "string", "description": a.Description}
		required = append(required, a.Name)
	}
	for _, p := range t.flags {
		properties[p.name] = schemaOf(p)
		if p.required {
			required = append(required, p.name)
		}
	}
	if t.settings {
		properties[settingsProperty] = map[string]any{"type": "object", "description": settingsDescription}
	}
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	description := t.short
	if strings.TrimSpace(t.long) != "" {
		description += "\n\n" + t.long
	}
	annotations := &mcp.ToolAnnotations{Title: t.short, ReadOnlyHint: t.entry.Kind == Read}
	if t.entry.Kind != Read {
		destructive := t.entry.Kind == Destructive
		annotations.DestructiveHint = &destructive
	}
	return &mcp.Tool{
		Name:        t.entry.Name(),
		Title:       t.short,
		Description: description,
		InputSchema: schema,
		Annotations: annotations,
	}
}

func schemaOf(p property) map[string]any {
	s := map[string]any{"description": p.description}
	switch p.kind {
	case "bool":
		s["type"] = "boolean"
	case "int", "int64", "uint":
		s["type"] = "integer"
	case "stringArray", "stringSlice":
		s["type"] = "array"
		s["items"] = map[string]any{"type": "string"}
	default:
		s["type"] = "string"
	}
	return s
}

func (t *tool) handler(root Root) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		out, err := t.run(ctx, root, req.Params.Arguments)
		result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}
		if err != nil {
			text := err.Error()
			if strings.TrimSpace(out) != "" {
				text = out + "\n" + text
			}
			result.Content = []mcp.Content{&mcp.TextContent{Text: text}}
			result.IsError = true
		}
		return result, nil
	}
}

func (t *tool) run(ctx context.Context, root Root, raw json.RawMessage) (string, error) {
	input := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &input); err != nil {
			return "", fmt.Errorf("the arguments are not a JSON object: %w", err)
		}
	}
	argv, cleanup, err := t.argv(input)
	defer cleanup()
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	cmd := root(&out)
	cmd.SetArgs(argv)
	err = cmd.ExecuteContext(ctx)
	return strings.TrimRight(out.String(), "\n"), err
}

// argv turns the input of a call into the arguments of the command. The positional arguments
// come after "--", so that a value is never read as an option.
func (t *tool) argv(input map[string]any) (argv []string, cleanup func(), err error) {
	cleanup = func() {}
	argv = append(argv, t.path...)
	known := map[string]bool{}
	for _, p := range t.flags {
		known[p.name] = true
		value, given := input[p.name]
		if !given || value == nil {
			if p.required {
				return nil, cleanup, fmt.Errorf("%s is needed", p.name)
			}
			continue
		}
		flags, err := flagArgs(p, value)
		if err != nil {
			return nil, cleanup, err
		}
		argv = append(argv, flags...)
	}
	if t.settings {
		known[settingsProperty] = true
		if value, given := input[settingsProperty]; given && value != nil {
			settings, ok := value.(map[string]any)
			if !ok {
				return nil, cleanup, fmt.Errorf("%s is a JSON object", settingsProperty)
			}
			file, err := writeSettings(settings)
			if err != nil {
				return nil, cleanup, err
			}
			cleanup = func() { _ = os.Remove(file) }
			argv = append(argv, "--file="+file)
		}
	}
	if t.jsonOutput {
		argv = append(argv, "--output=json")
	}
	argv = append(argv, "--")
	for _, a := range t.entry.Args {
		known[a.Name] = true
		value, ok := input[a.Name].(string)
		if !ok || strings.TrimSpace(value) == "" {
			return nil, cleanup, fmt.Errorf("%s is needed", a.Name)
		}
		argv = append(argv, value)
	}
	for name := range input {
		if !known[name] {
			return nil, cleanup, fmt.Errorf("%s is not an argument of %s", name, t.entry.Name())
		}
	}
	return argv, cleanup, nil
}

func flagArgs(p property, value any) ([]string, error) {
	switch p.kind {
	case "bool":
		on, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("%s is true or false", p.name)
		}
		return []string{"--" + p.flag + "=" + strconv.FormatBool(on)}, nil
	case "stringArray", "stringSlice":
		items, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("%s is a list of strings", p.name)
		}
		var args []string
		for _, item := range items {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s is a list of strings", p.name)
			}
			args = append(args, "--"+p.flag+"="+text)
		}
		return args, nil
	}
	switch v := value.(type) {
	case string:
		return []string{"--" + p.flag + "=" + v}, nil
	case float64:
		return []string{"--" + p.flag + "=" + strconv.FormatFloat(v, 'f', -1, 64)}, nil
	}
	return nil, fmt.Errorf("%s is a text or a number", p.name)
}

func writeSettings(settings map[string]any) (string, error) {
	data, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp("", "rmia-settings-*.json")
	if err != nil {
		return "", err
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}
