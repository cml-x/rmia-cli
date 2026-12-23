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
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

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
type Arg struct {
	Name, Description string
	Optional          bool
}

// Entry exposes one command, given by its path without rmia, such as "service status".
type Entry struct {
	Command string
	Kind    Kind
	Args    []Arg
	// Files are the options that take the path of a file. The agent gives each file as a name
	// and a content, written to a temporary folder for the time of the call.
	Files []string
	// Trees are the options written <path>=<file>. The agent gives each file as its path and a
	// content.
	Trees []string
	// Without are the options of the command the tool does not offer.
	Without []string
	// Always are the options without a value the tool gives on every call; it does not offer them.
	Always []string
	// Text answers what the command prints for a person, when its JSON is too long for an agent.
	Text bool
	// Description replaces the help of the command, when the tool does less than the command.
	Description string
}

// Name is the name of the tool: the path of the command, joined by underscores.
func (e Entry) Name() string { return strings.Join(strings.Fields(e.Command), "_") }

// Family exposes as one tool the same command of several kinds of objects, such as the status
// of an integration, of an API gateway and of a topic. The input says which kind is meant.
type Family struct {
	Name, Title, Description string
	Kind                     Kind
	// KindDescription says what each kind is.
	KindDescription string
	Args            []Arg
	Files           []string
	// Without are the options of the commands the tool does not offer.
	Without []string
	Members []Member
}

// Member is one kind of a family: the value the agent gives, and the command it stands for.
type Member struct{ Value, Command string }

// Root builds the command tree of rmia, writing what the commands print to out. It is called
// once per tool call: a cobra command keeps the options of its last run. only names the one
// command of rmia the call runs, such as service; empty, the tree has them all.
type Root func(out io.Writer, only string) *cobra.Command

// Local are the instructions of a server started on the machine of the user, with the session
// and the context of rmia login, set-bu and set-env.
const Local = `These tools are commands of the rmia CLI of RMIA Platform: service_status is rmia service status. They act with the rights of the user signed in on this machine, and what they create is what the console shows.

Call whoami first: it gives the business unit and the environment the other tools act in. business_unit and env change them for one call. If it answers "not signed in", ask the user to run rmia login in a terminal.
` + common

// Hosted are the instructions of a server reached over HTTP, where each call carries the
// session of its caller and no context is kept between two calls.
const Hosted = `These tools are commands of the rmia CLI of RMIA Platform: service_status is rmia service status. They act with the rights of the signed-in user, and what they create is what the console shows.

Nothing is kept between two calls: give business_unit, the id of the business unit, on every call, and env, the name or the alias of the environment, on every call that acts in an environment. bu_list gives the business units of the organization: ask the user which one when they did not name it and there are several, and before bu_create makes a new one. env_list gives the environments of a business unit. whoami gives the user and the organization.
` + common

const common = `
A state has a label and a signal: green ready, orange not ready, red failed, blue being prepared or deployed, gray not deployed or not activated (a service of the environment that is deploying is gray too). A change is written first (service_set, capacity_enable, resource_set) and reaches the cluster with the apply tool of the part. Integrations, API objects and messaging objects go through the resource_ tools, with their kind. Ask the user before a tool that takes something down or removes it.`

const (
	settingsProperty    = "settings"
	settingsDescription = "the settings as a JSON object, with the fields of the form in the console"
	kindProperty        = "kind"
)

// Roots gives the command tree a call runs in. A server of many callers gives each call the
// tree of its caller, read from the request.
type Roots func(ctx context.Context, req *mcp.CallToolRequest) (Root, error)

// New builds a server with one tool per entry and one per family, and the instructions given,
// Local or Hosted. Every call runs in the tree of root.
func New(version, instructions string, root Root, entries []Entry, families []Family) (*mcp.Server, error) {
	return build(version, instructions, root, func(context.Context, *mcp.CallToolRequest) (Root, error) { return root, nil }, entries, families, false)
}

// Shared builds one server for many callers, reached over HTTP. The tools are read once, from
// the tree of shape, which runs nothing; a call runs in the tree roots gives for it. Its callers
// have no rmia set-bu nor set-env: the answers do not send them there.
func Shared(version, instructions string, shape Root, roots Roots, entries []Entry, families []Family) (*mcp.Server, error) {
	return build(version, instructions, shape, roots, entries, families, true)
}

func build(version, instructions string, shape Root, roots Roots, entries []Entry, families []Family, hosted bool) (*mcp.Server, error) {
	if version == "" {
		version = "dev"
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: "rmia", Title: "RMIA Platform", Version: version},
		&mcp.ServerOptions{Instructions: instructions},
	)
	tree := shape(io.Discard, "")
	tools := make([]*tool, 0, len(entries)+len(families))
	named := commands{}
	for _, e := range entries {
		t, err := toolOfEntry(tree, e)
		if err != nil {
			return nil, err
		}
		tools = append(tools, t)
		named[e.Command] = command{tool: t, member: t.members[0]}
	}
	for _, f := range families {
		t, err := toolOfFamily(tree, f)
		if err != nil {
			return nil, err
		}
		tools = append(tools, t)
		for i, m := range f.Members {
			named[m.Command] = command{tool: t, member: t.members[i]}
		}
	}
	for _, t := range tools {
		t.hosted, t.commands = hosted, named
		server.AddTool(t.definition(), t.handler(roots))
	}
	return server, nil
}

// ServeStdio serves over the standard input and output until the client leaves.
func ServeStdio(ctx context.Context, server *mcp.Server) error {
	return server.Run(ctx, &mcp.StdioTransport{})
}

var served sync.Once

type property struct {
	name, flag, kind, description string
	required                      bool
}

// member is one command a tool can run.
type member struct {
	value      string
	path       []string
	flags      map[string]property
	settings   bool
	jsonOutput bool
}

type tool struct {
	name, title, description string
	kind                     Kind
	args                     []Arg
	files, trees             map[string]bool
	without                  map[string]bool
	always                   []string
	// kinds describes the kind property of a family; empty for a tool of one command.
	kinds   string
	members []*member
	// properties are the options of the members, in the order they first appear.
	properties []property
	settings   bool
	// hosted: the callers reach the server over HTTP and have no rmia set-bu nor set-env.
	hosted bool
	// commands are the commands of rmia the tools of the server run.
	commands commands
}

func toolOfEntry(tree *cobra.Command, e Entry) (*tool, error) {
	t := &tool{name: e.Name(), kind: e.Kind, args: e.Args, files: setOf(e.Files), trees: setOf(e.Trees), without: setOf(append(e.Always, e.Without...)), always: e.Always}
	cmd, err := t.add(tree, Member{Command: e.Command})
	if err != nil {
		return nil, err
	}
	needed, taken := positionals(cmd.Use)
	if taken != len(e.Args) {
		return nil, fmt.Errorf("mcp tool %q: the command takes %d arguments, the tool names %d", e.Command, taken, len(e.Args))
	}
	if e.Text {
		t.members[0].jsonOutput = false
	}
	for i, a := range e.Args {
		if a.Optional != (i >= needed) {
			return nil, fmt.Errorf("mcp tool %q: %s is optional in the tool or in the command, not in both", e.Command, a.Name)
		}
	}
	for _, name := range e.Always {
		if f := cmd.LocalFlags().Lookup(name); f == nil || f.Value.Type() != "bool" {
			return nil, fmt.Errorf("mcp tool %q: %s is not an option without a value of the command", e.Command, name)
		}
	}
	t.title, t.description = cmd.Short, cmd.Short
	if e.Description != "" {
		t.title, t.description = firstLine(e.Description), e.Description
	} else if strings.TrimSpace(cmd.Long) != "" {
		t.description += "\n\n" + cmd.Long
	}
	return t, t.checkFiles()
}

func toolOfFamily(tree *cobra.Command, f Family) (*tool, error) {
	t := &tool{
		name: f.Name, title: f.Title, description: f.Title + "\n\n" + f.Description,
		kind: f.Kind, args: f.Args, files: setOf(f.Files), kinds: f.KindDescription, without: setOf(f.Without),
	}
	if len(f.Members) == 0 || strings.TrimSpace(f.KindDescription) == "" {
		return nil, fmt.Errorf("mcp tool %q: a family has members and says what its kinds are", f.Name)
	}
	for _, m := range f.Members {
		cmd, err := t.add(tree, m)
		if err != nil {
			return nil, err
		}
		if _, taken := positionals(cmd.Use); taken != len(f.Args) {
			return nil, fmt.Errorf("mcp tool %q: %s takes %d arguments, the tool names %d", f.Name, m.Command, taken, len(f.Args))
		}
	}
	return t, t.checkFiles()
}

// checkFiles refuses a file option no command of the tool has.
func (t *tool) checkFiles() error {
	for _, name := range slices.Concat(slices.Collect(maps.Keys(t.files)), slices.Collect(maps.Keys(t.trees))) {
		found := false
		for _, p := range t.properties {
			found = found || p.flag == name
		}
		if !found {
			return fmt.Errorf("mcp tool %q: no command has an option --%s", t.name, name)
		}
	}
	return nil
}

func setOf(names []string) map[string]bool {
	set := map[string]bool{}
	for _, name := range names {
		set[name] = true
	}
	return set
}

// add reads the options of a command into the tool.
func (t *tool) add(tree *cobra.Command, m Member) (*cobra.Command, error) {
	path := strings.Fields(m.Command)
	cmd, rest, err := tree.Find(path)
	if err != nil || len(rest) > 0 || cmd == tree || cmd.HasSubCommands() {
		return nil, fmt.Errorf("mcp tool %q: no command %q", t.name, m.Command)
	}
	local := cmd.LocalFlags()
	one := &member{value: m.Value, path: path, flags: map[string]property{}}
	one.settings = local.Lookup("file") != nil && local.Lookup("set") != nil
	one.jsonOutput = local.Lookup("output") != nil
	t.settings = t.settings || one.settings
	local.VisitAll(func(f *pflag.Flag) {
		switch {
		case f.Name == "help" || f.Name == "output" || t.without[f.Name]:
			return
		case one.settings && (f.Name == "file" || f.Name == "set"):
			return
		}
		_, required := f.Annotations[cobra.BashCompOneRequiredFlag]
		p := property{
			name:        strings.ReplaceAll(f.Name, "-", "_"),
			flag:        f.Name,
			kind:        f.Value.Type(),
			description: strings.TrimSuffix(f.Usage, " (required)"),
			required:    required,
		}
		switch {
		case t.files[f.Name]:
			p.kind = "files"
		case t.trees[f.Name]:
			p.kind = "tree"
		}
		one.flags[p.name] = p
		if !t.has(p.name) {
			t.properties = append(t.properties, p)
		}
	})
	t.members = append(t.members, one)
	return cmd, nil
}

func (t *tool) has(name string) bool {
	for _, p := range t.properties {
		if p.name == name {
			return true
		}
	}
	return false
}

// positionals counts the arguments a command needs and takes, from its usage line.
func positionals(use string) (needed, taken int) {
	for _, word := range strings.Fields(use)[1:] {
		switch {
		case strings.HasPrefix(word, "<"):
			needed++
			taken++
		case strings.HasPrefix(word, "[<"):
			taken++
		}
	}
	return needed, taken
}

// kindsWith names the kinds that take an option, or nothing when they all do.
func (t *tool) kindsWith(name string) []string {
	var with []string
	for _, m := range t.members {
		if _, ok := m.flags[name]; ok {
			with = append(with, m.value)
		}
	}
	if len(with) == len(t.members) {
		return nil
	}
	return with
}

func (t *tool) definition() *mcp.Tool {
	properties := map[string]any{}
	required := []string{}
	if t.kinds != "" {
		values := make([]string, 0, len(t.members))
		for _, m := range t.members {
			values = append(values, m.value)
		}
		properties[kindProperty] = map[string]any{"type": "string", "enum": values, "description": t.kinds}
		required = append(required, kindProperty)
	}
	for _, a := range t.args {
		properties[a.Name] = map[string]any{"type": "string", "description": a.Description}
		if !a.Optional {
			required = append(required, a.Name)
		}
	}
	for _, p := range t.properties {
		p.description = t.reworded(p.description)
		only := t.kindsWith(p.name)
		if len(only) > 0 {
			p.description += " (" + kindProperty + " " + strings.Join(only, ", ") + " only)"
		}
		properties[p.name] = schemaOf(p)
		if p.required && len(only) == 0 {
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
	annotations := &mcp.ToolAnnotations{Title: t.title, ReadOnlyHint: t.kind == Read}
	if t.kind != Read {
		destructive := t.kind == Destructive
		annotations.DestructiveHint = &destructive
	}
	return &mcp.Tool{
		Name:        t.name,
		Title:       t.title,
		Description: t.help(t.description),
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
	case "tree":
		s["type"] = "array"
		s["description"] = "files to create or replace, each given by its path and its whole content"
		s["items"] = map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}},
			"required":             []string{"path", "content"},
			"additionalProperties": false,
		}
	case "files":
		s["type"] = "array"
		s["description"] = "files, each given by its name and its content: " + p.description
		s["items"] = map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"name": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}},
			"required":             []string{"name", "content"},
			"additionalProperties": false,
		}
	default:
		s["type"] = "string"
	}
	return s
}

func (t *tool) handler(roots Roots) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		root, err := roots(ctx, req)
		if err != nil {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}, IsError: true}, nil
		}
		out, err := t.run(ctx, root, req.Params.Arguments)
		out = t.reworded(out)
		result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}
		if err != nil {
			text := t.reworded(err.Error())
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
	// Nobody started a server from the file explorer: cobra looks for it on every run otherwise,
	// which on Windows lists the processes of the machine.
	served.Do(func() { cobra.MousetrapHelpText = "" })
	var out bytes.Buffer
	cmd := root(&out, argv[0])
	cmd.SetArgs(argv)
	err = cmd.ExecuteContext(ctx)
	return strings.TrimRight(out.String(), "\n"), err
}

// member is the command a call is for: the only one, or the one of the kind given.
func (t *tool) member(input map[string]any) (*member, error) {
	if t.kinds == "" {
		return t.members[0], nil
	}
	value, _ := input[kindProperty].(string)
	values := make([]string, 0, len(t.members))
	for _, m := range t.members {
		if m.value == value {
			return m, nil
		}
		values = append(values, m.value)
	}
	return nil, fmt.Errorf("%s is one of %s", kindProperty, strings.Join(values, ", "))
}

// argv turns the input of a call into the arguments of the command. The positional arguments
// come after "--", so that a value is never read as an option.
func (t *tool) argv(input map[string]any) (argv []string, cleanup func(), err error) {
	var temporary []string
	cleanup = func() {
		for _, path := range temporary {
			_ = os.RemoveAll(path)
		}
	}
	m, err := t.member(input)
	if err != nil {
		return nil, cleanup, err
	}
	argv = append(argv, m.path...)
	for _, name := range t.always {
		argv = append(argv, "--"+name)
	}
	known := map[string]bool{kindProperty: t.kinds != ""}
	for _, shared := range t.properties {
		known[shared.name] = true
		value, given := input[shared.name]
		given = given && value != nil
		p, taken := m.flags[shared.name]
		switch {
		case given && !taken:
			return nil, cleanup, fmt.Errorf("%s is not an argument for %s %s", shared.name, kindProperty, m.value)
		case !given && taken && p.required:
			return nil, cleanup, fmt.Errorf("%s is needed", p.name)
		case !given:
			continue
		}
		if p.kind == "files" || p.kind == "tree" {
			write := writeFiles
			if p.kind == "tree" {
				write = writeTree
			}
			folder, paths, err := write(p, value)
			if folder != "" {
				temporary = append(temporary, folder)
			}
			if err != nil {
				return nil, cleanup, err
			}
			for _, path := range paths {
				argv = append(argv, "--"+p.flag+"="+path)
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
			switch {
			case !m.settings:
				return nil, cleanup, fmt.Errorf("%s is not an argument for %s %s", settingsProperty, kindProperty, m.value)
			case !ok:
				return nil, cleanup, fmt.Errorf("%s is a JSON object", settingsProperty)
			}
			file, err := writeSettings(settings)
			if err != nil {
				return nil, cleanup, err
			}
			temporary = append(temporary, file)
			argv = append(argv, "--file="+file)
		}
	}
	if m.jsonOutput {
		argv = append(argv, "--output=json")
	}
	argv = append(argv, "--")
	for i, a := range t.args {
		known[a.Name] = true
		value, given := input[a.Name]
		text, ok := value.(string)
		switch {
		case (!given || value == nil) && a.Optional:
			for _, later := range t.args[i+1:] {
				if input[later.Name] != nil {
					return nil, cleanup, fmt.Errorf("%s is needed when %s is given", a.Name, later.Name)
				}
			}
			continue
		case !ok || strings.TrimSpace(text) == "":
			return nil, cleanup, fmt.Errorf("%s is needed", a.Name)
		}
		argv = append(argv, text)
	}
	for name := range input {
		if !known[name] {
			return nil, cleanup, fmt.Errorf("%s is not an argument of %s", name, t.name)
		}
	}
	return argv, cleanup, nil
}

// writeFiles writes the files an agent gave by name and content into a temporary folder, and
// gives their paths. The folder is returned even on an error, to be removed.
func writeFiles(p property, value any) (folder string, paths []string, err error) {
	items, ok := value.([]any)
	if !ok {
		return "", nil, fmt.Errorf("%s is a list of files, each with a name and a content", p.name)
	}
	folder, err = os.MkdirTemp("", "rmia-files-*")
	if err != nil {
		return "", nil, err
	}
	for _, item := range items {
		file, _ := item.(map[string]any)
		name, _ := file["name"].(string)
		content, hasContent := file["content"].(string)
		if name == "" || name != filepath.Base(name) || name == "." || name == ".." || !hasContent {
			return folder, nil, fmt.Errorf("%s: each file has a name without a folder, and a content", p.name)
		}
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return folder, nil, err
		}
		paths = append(paths, path)
	}
	return folder, paths, nil
}

// writeTree writes contents given by their path, and gives <path>=<file> for each. The path only
// names the file to the command: the one on the disk is numbered.
func writeTree(p property, value any) (folder string, pairs []string, err error) {
	items, ok := value.([]any)
	if !ok {
		return "", nil, fmt.Errorf("%s is a list of files, each with a path and a content", p.name)
	}
	folder, err = os.MkdirTemp("", "rmia-files-*")
	if err != nil {
		return "", nil, err
	}
	for i, item := range items {
		file, _ := item.(map[string]any)
		name, _ := file["path"].(string)
		content, hasContent := file["content"].(string)
		if name == "" || strings.Contains(name, "=") || !hasContent {
			return folder, nil, fmt.Errorf("%s: each file has a path, without =, and a content", p.name)
		}
		path := filepath.Join(folder, strconv.Itoa(i))
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return folder, nil, err
		}
		pairs = append(pairs, name+"="+path)
	}
	return folder, pairs, nil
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

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
