package mcpserver

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Toolset names a group of tools. A tool is declared once, with its group; the hosted server and
// rmia mcp serve both read that declaration.
type Toolset string

const (
	// Projects holds what reads and writes the code of a project.
	Projects Toolset = "projects"
	// Operations holds what acts on what is deployed in an environment, or watches it run.
	Operations Toolset = "operations"
	// Infra holds what configures the environments themselves and what they run on.
	Infra Toolset = "infra"
	// Common marks a tool announced whatever the groups asked for. It cannot be asked for.
	Common Toolset = "common"
)

// Toolsets are the groups a caller may ask for.
func Toolsets() []Toolset { return []Toolset{Projects, Operations, Infra} }

// Selection is what a caller asked to be shown. It gives no right: the API decides what the user
// may do.
type Selection struct {
	// Toolsets are the groups asked for, in the order of Toolsets; none stands for all of them.
	Toolsets []Toolset
	// ReadOnly leaves out every tool that changes something.
	ReadOnly bool
	// Discovery announces a few tools only, with tool_search to find the others and tool_call to
	// run them.
	Discovery bool
}

// ParseToolsets reads names separated by commas. An empty text asks for every group; a name that
// is not one of a group is an error that lists them.
func ParseToolsets(text string) ([]Toolset, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	asked := map[Toolset]bool{}
	for _, name := range strings.Split(text, ",") {
		set := Toolset(strings.TrimSpace(name))
		if !slices.Contains(Toolsets(), set) {
			return nil, fmt.Errorf("unknown toolset %q: the valid ones are %s", string(set), namesOf(Toolsets()))
		}
		asked[set] = true
	}
	var sets []Toolset
	for _, set := range Toolsets() {
		if asked[set] {
			sets = append(sets, set)
		}
	}
	return sets, nil
}

func namesOf(sets []Toolset) string {
	names := make([]string, len(sets))
	for i, set := range sets {
		names[i] = string(set)
	}
	return strings.Join(names, ", ")
}

func (s Selection) has(set Toolset) bool {
	return len(s.Toolsets) == 0 || slices.Contains(s.Toolsets, set)
}

func (s Selection) offers(t *tool) bool {
	return (t.toolset == Common || s.has(t.toolset)) && (!s.ReadOnly || t.kind == Read)
}

// Name is the short name of the server for this selection.
func (s Selection) Name() string {
	if len(s.Toolsets) == 1 {
		return "rmia-" + string(s.Toolsets[0])
	}
	return "rmia"
}

// announced shows a caller the tools of its selection, and the instructions written for them. A
// tool left out is not run either, as if the server did not have it.
func announced(tools []*tool, server mcp.Implementation, hosted bool, chosen func(mcp.Request) Selection) mcp.Middleware {
	index := indexOf(tools)
	byName := index.byName
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			asked := chosen(req)
			if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && params != nil {
				if t := byName[params.Name]; t != nil && !asked.offers(t) {
					return failed(asked.refusal(t)), nil
				}
				if answer := asked.discover(params, index); answer != nil {
					return answer, nil
				}
			}
			result, err := next(ctx, method, req)
			if err != nil {
				return result, err
			}
			server := server
			server.Name = asked.Name()
			switch answer := result.(type) {
			case *mcp.ListToolsResult:
				shown := *answer
				shown.Tools = slices.DeleteFunc(slices.Clone(answer.Tools), func(listed *mcp.Tool) bool {
					t := byName[listed.Name]
					return t != nil && !asked.announces(t)
				})
				if asked.Discovery {
					shown.Tools = append(shown.Tools, asked.discoveryTools()...)
				}
				return &shown, nil
			case *mcp.InitializeResult:
				shown := *answer
				shown.Instructions = asked.instructions(hosted)
				shown.ServerInfo = &server
				return &shown, nil
			case *mcp.DiscoverResult:
				shown := *answer
				shown.Instructions = asked.instructions(hosted)
				shown.Meta = maps.Clone(answer.Meta)
				if shown.Meta == nil {
					shown.Meta = mcp.Meta{}
				}
				shown.Meta[mcp.MetaKeyServerInfo] = &server
				return &shown, nil
			}
			return result, nil
		}
	}
}

func (s Selection) refusal(t *tool) string {
	if s.ReadOnly && t.kind != Read {
		return t.name + " changes something, and this connection only reads"
	}
	return fmt.Sprintf("%s is in the group %s, and this connection has only %s: the user can add the group to the address of the server", t.name, t.toolset, namesOf(s.Toolsets))
}

const (
	localContext = `They act with the rights of the user signed in on this machine, and what they create is what the console shows.

Call whoami first: it gives the business unit and the environment the other tools act in. business_unit and env change them for one call. If it answers "not signed in", ask the user to run rmia login in a terminal.`

	hostedContext = `They act with the rights of the signed-in user, and what they create is what the console shows.

Nothing is kept between two calls: give business_unit, the id of the business unit, on every call, and env, the name or the alias of the environment, on every call that acts in an environment. bu_list gives the business units of the organization: ask the user which one when they did not name it and there are several. env_list gives the environments of a business unit. whoami gives the user and the organization.`

	aboutProjects = `projects is for the code: it creates projects, reads and writes their files, searches the Camel catalog and publishes releases. It deploys nothing: a release is what operations runs in an environment.`

	aboutOperations = `operations is for what runs in an environment: it creates, deploys, follows and takes down integrations, API objects, messaging objects and the AI gateways, models and tool servers of Agent Router, and makes configurations available to them.`

	aboutInfra = `infra is for the environments themselves and what they run on: business units, clusters, targets, environments, their services and capacities, private links, network policies and the routing of the logs. What it changes reaches everything an environment runs.`

	otherToolsets = `When an answer names a tool this connection does not have, it is in another group.`

	fewAnnounced = `Only a few of these tools are announced. tool_search finds the others by what they do and gives their arguments, tool_call runs one by its name. When a tool named here or in an answer is not announced, use them.`

	onlyReads = `This connection has only the tools that read: nothing can be changed with it.`

	states = `A state has a label and a signal: green ready, orange not ready, red failed, blue being prepared or deployed, gray not deployed or not activated (a service of the environment that is deploying is gray too).`

	writtenThenApplied = `A change is written first (%s) and reaches the cluster with the apply tool of the part.`

	resources = `Integrations, API objects, messaging objects and the objects of Agent Router go through the resource_ tools, with their kind. An API gateway or an AI gateway receives calls on its access points: gateway_listener_options gives the domains and the certificates one can use, secret_distribute makes the certificate available when it is not, gateway_listener_add adds the access point, resource_apply opens it.`

	beforeCreatingAUnit = `Ask the user before bu_create makes a business unit.`

	askFirst = `Ask the user before a tool that takes something down or removes it.`
)

// instructions are what a client reads of the server before it calls a tool.
func (s Selection) instructions(hosted bool) string {
	situation := localContext
	if hosted {
		situation = hostedContext
	}
	sets := s.Toolsets
	if len(sets) == 0 {
		sets = Toolsets()
	}
	about := []string{"The tools are in the groups projects, operations and infra; this connection has " + namesOf(sets) + "."}
	var rules, written []string
	if s.has(Projects) {
		about = append(about, aboutProjects)
	}
	if s.has(Operations) {
		about = append(about, aboutOperations)
		written = append(written, "resource_set", "resource_scale", "resource_capacity_set")
	}
	if s.has(Infra) {
		about = append(about, aboutInfra)
		written = append(written, "service_set", "capacity_enable", "policy_rules")
	}
	if len(sets) < len(Toolsets()) {
		about = append(about, otherToolsets)
	}
	if s.Discovery {
		about = append(about, fewAnnounced)
	}
	if s.has(Operations) || s.has(Infra) {
		rules = append(rules, states)
	}
	if s.has(Operations) {
		rules = append(rules, resources)
	}
	if s.ReadOnly {
		rules = append(rules, onlyReads)
	} else {
		if len(written) > 0 {
			rules = append(rules, fmt.Sprintf(writtenThenApplied, strings.Join(written, ", ")))
		}
		if s.has(Infra) {
			rules = append(rules, beforeCreatingAUnit)
		}
		rules = append(rules, askFirst)
	}
	return "These tools are commands of the rmia CLI of RMIA Platform. " + situation + "\n\n" + strings.Join(about, " ") + "\n\n" + strings.Join(rules, " ")
}
