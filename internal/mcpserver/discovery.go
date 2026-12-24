package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The names of the two tools a connection in discovery has besides those pinned.
const (
	searchTool = "tool_search"
	callTool   = "tool_call"
)

const (
	usualFound = 5
	mostFound  = 20
	// mostAnswered is how large an answer of tool_search is, in bytes.
	mostAnswered = 60 << 10
)

// pinned are the tools a connection in discovery announces, when its selection has them.
var pinned = map[string]bool{
	"whoami": true, "bu_list": true, "env_list": true, "env_status": true,
	"resource_list": true, "resource_status": true, "health_check": true,
}

func (s Selection) announces(t *tool) bool {
	return s.offers(t) && (!s.Discovery || pinned[t.name])
}

// discoveryTools are the definitions of tool_search and tool_call for a selection.
func (s Selection) discoveryTools() []*mcp.Tool {
	sets := s.Toolsets
	if len(sets) == 0 {
		sets = Toolsets()
	}
	call := &mcp.ToolAnnotations{Title: "Call a tool found with tool_search", ReadOnlyHint: s.ReadOnly}
	about := "Runs a tool of this server by its name, with the arguments its inputSchema describes, as tool_search gives them. The call is the same as a direct one: same rights, same checks, same answer."
	if !s.ReadOnly {
		destructive := true
		call.DestructiveHint = &destructive
		about += "\n\nWhen tool_search says the tool is destructive, ask the user before the call."
	}
	return []*mcp.Tool{{
		Name:  searchTool,
		Title: "Find the tools for a task",
		Description: `Finds, among all the tools of this connection, those for a task, the best first: name, group, description, inputSchema, and whether each only reads or takes something down. Most tools are not announced: search before you conclude that something cannot be done.

Write query in English, with the words of the task: "restart an integration", "kafka topic", "publish a release", or the name of a tool.
Next: tool_call with the name of one and its arguments.`,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"query"},
			"properties": map[string]any{
				"query":   map[string]any{"type": "string", "description": "what you want to do, or words of it, in English"},
				"toolset": map[string]any{"type": "string", "enum": sets, "description": "keep the tools of this group"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": mostFound, "description": fmt.Sprintf("how many tools to give, %d by default and %d at most", usualFound, mostFound)},
			},
		},
		Annotations: &mcp.ToolAnnotations{Title: "Find the tools for a task", ReadOnlyHint: true},
	}, {
		Name:        callTool,
		Title:       "Call a tool found with tool_search",
		Description: about,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"name"},
			"properties": map[string]any{
				"name":      map[string]any{"type": "string", "description": "the name of the tool, as tool_search gives it"},
				"arguments": map[string]any{"type": "object", "description": "the arguments of the tool, as its inputSchema describes them"},
			},
		},
		Annotations: call,
	}}
}

// strict decodes the arguments of a call and refuses one that is not known.
func strict(raw json.RawMessage, into any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(into)
}

type calledTool struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func readCall(raw json.RawMessage) (calledTool, error) {
	var asked calledTool
	if err := strict(raw, &asked); err != nil {
		return asked, fmt.Errorf("the arguments of %s are name and arguments: %w", callTool, err)
	}
	given := bytes.TrimSpace(asked.Arguments)
	if bytes.Equal(given, []byte("null")) {
		asked.Arguments, given = nil, nil
	}
	switch {
	case asked.Name == "":
		return asked, fmt.Errorf("name is needed: %s gives the names of the tools", searchTool)
	case asked.Name == callTool || asked.Name == searchTool:
		return asked, fmt.Errorf("call %s directly", asked.Name)
	case len(given) > 0 && given[0] != '{':
		return asked, fmt.Errorf("arguments is a JSON object, as the inputSchema of %s describes it", asked.Name)
	}
	return asked, nil
}

// unwrapped turns a call of tool_call into the call of the tool it names, before anything else
// sees it: what checks, counts and reports a direct call does the same for this one.
func unwrapped(chosen func(mcp.Request) Selection) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if !ok || call.Params == nil || call.Params.Name != callTool || !chosen(req).Discovery {
				return next(ctx, method, req)
			}
			asked, err := readCall(call.Params.Arguments)
			if err != nil {
				return next(ctx, method, req) // Answered by announced, once it is reported.
			}
			direct, params := *call, *call.Params
			params.Name, params.Arguments = asked.Name, asked.Arguments
			direct.Params = &params
			return next(ctx, method, &direct)
		}
	}
}

func failed(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// discover answers the calls that only a connection in discovery makes: tool_search, a tool_call
// that names nothing to run, and a tool that does not exist. It gives nil for the others.
func (s Selection) discover(params *mcp.CallToolParamsRaw, index *toolIndex) *mcp.CallToolResult {
	switch {
	case !s.Discovery:
		return nil
	case params.Name == callTool:
		_, err := readCall(params.Arguments)
		if err == nil {
			return nil
		}
		return failed(err.Error())
	case params.Name == searchTool:
		answer, err := index.answer(s, params.Arguments)
		if err != nil {
			return failed(err.Error())
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: answer}}}
	case index.byName[params.Name] == nil:
		return failed(fmt.Sprintf("no tool is named %s: find it with %s", params.Name, searchTool))
	}
	return nil
}

type foundTool struct {
	Name        string  `json:"name"`
	Toolset     Toolset `json:"toolset"`
	ReadOnly    bool    `json:"readOnly"`
	Destructive bool    `json:"destructive"`
	Description string  `json:"description"`
	InputSchema any     `json:"inputSchema"`
}

type searchAnswer struct {
	Tools []foundTool `json:"tools"`
	// Others are the names of the next best ones.
	Others []string `json:"others,omitempty"`
	Note   string   `json:"note,omitempty"`
}

// toolIndex finds tools by the words of their name, title, arguments and description.
type toolIndex struct {
	tools  []*tool
	byName map[string]*tool
	// weights are, for each tool, what each of its words is worth.
	weights []map[string]float64
	// rarity is what a word is worth, more when fewer tools have it.
	rarity map[string]float64
}

func indexOf(tools []*tool) *toolIndex {
	x := &toolIndex{tools: tools, byName: map[string]*tool{}, rarity: map[string]float64{}}
	for _, t := range tools {
		x.byName[t.name] = t
		weights := map[string]float64{}
		// A word counts once, where it says the most.
		put := func(text string, worth float64) {
			for _, word := range wordsOf(text) {
				weights[word] = max(weights[word], worth)
			}
		}
		put(t.name, 6)
		put(t.title, 4)
		for _, m := range t.members {
			put(m.value+" "+strings.Join(m.path, " "), 3)
		}
		put(t.kinds, 2)
		for _, a := range t.args {
			put(a.Name, 1)
		}
		for _, p := range t.properties {
			put(p.name, 1)
		}
		put(t.help(t.description), 1)
		for word := range weights {
			x.rarity[word]++
		}
		x.weights = append(x.weights, weights)
	}
	for word, tools := range x.rarity {
		x.rarity[word] = math.Log(1 + float64(len(x.tools))/tools)
	}
	return x
}

func (x *toolIndex) search(s Selection, query string, set Toolset) []*tool {
	type scored struct {
		tool  *tool
		score float64
	}
	var found []scored
	// A word the request does not have, only meant by one it has, counts half.
	words := map[string]float64{}
	for _, word := range wordsOf(query) {
		words[word] = 1
		for _, other := range meant[word] {
			words[stem(other)] = max(words[stem(other)], 0.5)
		}
	}
	for i, t := range x.tools {
		if !s.offers(t) || (set != "" && t.toolset != set) {
			continue
		}
		score := 0.0
		for word, worth := range words {
			score += worth * x.weights[i][word] * x.rarity[word]
		}
		if t.name == strings.TrimSpace(query) {
			score = math.Inf(1)
		}
		if score > 0 {
			found = append(found, scored{t, score})
		}
	}
	slices.SortStableFunc(found, func(a, b scored) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return strings.Compare(a.tool.name, b.tool.name)
	})
	tools := make([]*tool, len(found))
	for i, f := range found {
		tools[i] = f.tool
	}
	return tools
}

func (x *toolIndex) answer(s Selection, raw json.RawMessage) (string, error) {
	asked := struct {
		Query   string  `json:"query"`
		Toolset Toolset `json:"toolset"`
		Limit   *int    `json:"limit"`
	}{}
	if err := strict(raw, &asked); err != nil {
		return "", fmt.Errorf("the arguments of %s are query, toolset and limit: %w", searchTool, err)
	}
	limit := usualFound
	if asked.Limit != nil {
		limit = *asked.Limit
	}
	switch {
	case strings.TrimSpace(asked.Query) == "":
		return "", fmt.Errorf("query is needed: say what you want to do")
	case limit < 1 || limit > mostFound:
		return "", fmt.Errorf("limit goes from 1 to %d", mostFound)
	case asked.Toolset != "" && !slices.Contains(Toolsets(), asked.Toolset):
		return "", fmt.Errorf("unknown toolset %q: the valid ones are %s", asked.Toolset, namesOf(Toolsets()))
	case asked.Toolset != "" && !s.has(asked.Toolset):
		return "", fmt.Errorf("this connection has only the groups %s: the user can add %s to the address of the server", namesOf(s.Toolsets), asked.Toolset)
	}
	found := x.search(s, asked.Query, asked.Toolset)
	answer := searchAnswer{Tools: []foundTool{}}
	if len(found) == 0 {
		answer.Note = "No tool has these words. Here are the names of all of them: search again with other words, in English."
		for _, t := range x.tools {
			if s.offers(t) && (asked.Toolset == "" || t.toolset == asked.Toolset) {
				answer.Others = append(answer.Others, t.name)
			}
		}
	}
	size := 0
	for i, t := range found {
		if i < limit {
			definition := t.definition()
			one := foundTool{t.name, t.toolset, t.kind == Read, t.kind == Destructive, definition.Description, definition.InputSchema}
			data, err := json.Marshal(one)
			if err != nil {
				return "", err
			}
			if size += len(data); size <= mostAnswered-2<<10 {
				answer.Tools = append(answer.Tools, one)
				continue
			}
			answer.Note = "The answer is cut, it would be too long: search the name of one of the others for its arguments."
			limit = i
		}
		if len(answer.Others) == usualFound {
			break
		}
		answer.Others = append(answer.Others, t.name)
	}
	data, err := json.Marshal(answer)
	return string(data), err
}

// ignored are words that tell nothing of a task.
var ignored = setOf(strings.Fields("a an and are as at be by can do for from get give how i in into is it its my no not of on one or that the them then there this to up what when which with you your want need tool rmia"))

// meant are words of a request the commands say in another way.
var meant = stemmed(map[string][]string{
	"restart": {"recycle", "apply"}, "stop": {"recycle"}, "undeploy": {"recycle"}, "remove": {"delete"}, "destroy": {"delete"},
	"deploy": {"apply"}, "redeploy": {"apply"}, "launch": {"apply"}, "start": {"apply"},
	"kafka": {"stream"}, "broker": {"stream", "cluster"}, "flow": {"integration"},
	"contract": {"schema"}, "openapi": {"schema"}, "avro": {"schema"}, "asyncapi": {"schema"},
	"tag": {"release"}, "commit": {"history"}, "credential": {"secret"}, "password": {"secret"},
	"cpu": {"usage", "capacity"}, "memory": {"usage", "capacity"}, "replica": {"scale", "instance"},
	"why": {"health", "error"}, "diagnose": {"health"}, "fail": {"error", "health"}, "crash": {"error", "health"}, "slow": {"trace"},
	"undo": {"rollback"}, "revert": {"rollback"}, "vpn": {"link"}, "firewall": {"policy"}, "namespace": {"env"}, "environment": {"env"},
	"edit": {"write"}, "compare": {"diff"}, "check": {"validate"},
})

func stemmed(words map[string][]string) map[string][]string {
	by := map[string][]string{}
	for word, others := range words {
		by[stem(word)] = others
	}
	return by
}

// wordsOf gives the words of a text in one form, each once.
func wordsOf(text string) []string {
	var words []string
	put := func(word string) {
		if !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(word) < 2 || ignored[word] {
			continue
		}
		put(stem(word))
	}
	return words
}

// stem drops the endings of the plural and of the verbs, the same way in a request and in a help.
func stem(word string) string {
	for _, end := range []struct{ from, to string }{{"ies", "y"}, {"ing", ""}, {"ied", "y"}, {"ed", ""}, {"es", "e"}, {"s", ""}} {
		if base, ok := strings.CutSuffix(word, end.from); ok && len(base) >= 3 && !strings.HasSuffix(base, "s") {
			word = base + end.to
			break
		}
	}
	return strings.TrimSuffix(word, "e")
}
