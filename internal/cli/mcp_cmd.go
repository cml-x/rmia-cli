package cli

import (
	"context"
	"io"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

var (
	mcpService  = mcpserver.Arg{Name: "service", Description: "the service: integration-engine, event-streams, logging or secret-service"}
	mcpLink     = mcpserver.Arg{Name: "name", Description: "the name of the private link, as link_list gives it"}
	mcpPolicy   = mcpserver.Arg{Name: "name", Description: "the name of the network policy, as policy_list gives it"}
	mcpPart     = mcpserver.Arg{Name: "part", Description: "the part of the environment, as <kind>/<name>: service/<service>, link/<link>, policy/<policy> or destination/<name>"}
	mcpReadPart = mcpserver.Arg{Name: "part", Description: "what has the capacities, as <kind>/<name>: service/<service>, link/<link>, policy/<policy>, destination/<name>, or an object as resource_list gives it, such as integration/<name>, api-gateway/<name> or stream-cluster/<name>"}
	mcpAppPart  = mcpserver.Arg{Name: "part", Description: "the part of the environment, as <kind>/<name>: service/<service>, link/<link>, policy/<policy>, destination/<name>, flow/<name>, or app/<name> for any application, such as an integration by the name or the application resource_list gives"}
	mcpCapacity = mcpserver.Arg{Name: "capacity", Description: "the identifier of the capacity, as capacity_list gives it"}
	mcpName     = mcpserver.Arg{Name: "name", Description: "the name of the object, as resource_list gives it"}
	mcpSecret   = mcpserver.Arg{Name: "name", Description: "the name of the configuration, as secret_list gives it"}
)

var mcpProject = mcpserver.Arg{Name: "name", Description: "the name of the project, as project_list gives it"}

func mcpArgs(args ...mcpserver.Arg) []mcpserver.Arg { return args }

const mcpProjectCreate = `Create a project, from a template or empty

Creates a private project in the Git source of the business unit, as the console does: from a template (template, as project_templates lists them), with its files, topics and labels; without one, empty, with a first commit. A business unit without a Git source gets the Managed Git Provider, as in the console.

The project is created on the platform and its files are written nowhere else: the user gets them on their machine with rmia project fetch <name>.

Needs:    business_unit, or the business unit of whoami.
Writes:   the project in the Git source.
Again:    refused: the name is taken.
Next:     project_write to put its routes in it, then resource_create with kind integration and project, to run them.`

const mcpProjectWrite = `Create, change, rename and delete files of a project, in one commit

Changes the files named and no other, in one commit with message, on the default branch or on branch. file gives each file to create or replace, by its path in the project and its whole content; move renames, as <old path>=<new path>; remove deletes. Routes go under src/main/resources, each file with the resources it names beside it.

regenerate_pom also brings pom.xml up to date in the same commit: the dependencies the routes need are added, and the file is made when there is none. Give true whenever routes change, and always for an empty project, which cannot be built without it.

Needs:    business_unit, or the business unit of whoami.
Writes:   one commit on the branch of the project.
Again:    safe; with nothing changed, nothing is sent.
Next:     resource_create with kind integration and project, or resource_apply when one exists. To run exactly this version, project_release, then ref with its tag.`

const mcpRouteInit = `Give a basic route in the YAML DSL, ready to run

Gives the text of an Apache Camel route in the YAML DSL that runs as it is: it starts from from (default a timer that ticks every 10 seconds) and logs the body of each message; from a timer it first sets the body to a greeting. Nothing is written and the platform is not called.

Needs:    nothing.
Writes:   nothing.
Next:     change the route if needed, then resource_create with kind integration and routes, a file named as file with this text, and apply true.`

const mcpCatalogList = `Search the Camel components, kamelets and processors a route can use

Searches the catalog of the integration editor of the console: the components of Camel, the kamelets and the processors, for one runtime and one version of Camel. The integrations of the platform run on Quarkus: give runtime quarkus. query searches the names, the titles and the descriptions; tag keeps the entries carrying every tag given, such as messaging, consumerOnly or source.

Writes:   nothing.
Next:     project_catalog_show with a name, before writing it in a route.`

const mcpCatalogShow = `Show the options of a component, a kamelet or a processor

Gives what writing it in a route needs: for a component its URI syntax and Maven artifact, and for each property its type, default, allowed values and whether it is required or secret. The integrations of the platform run on Quarkus: give runtime quarkus. A large component has more than a hundred properties: query keeps those that hold a text.

Writes:   nothing.
Next:     write the route, then resource_create, or project_write for a project.`

// mcpTools are the commands an agent reaches through MCP, one tool each, on rmia mcp serve and on
// the hosted server. Each of them acts through the API of the platform and nothing else: the
// commands that reach a server over SSH or read a file of the machine (mcpLocalTools), those that
// read or write a folder of the machine (project create is served without its files, and project
// write takes them from the call), and those that sign in or change the context of the machine
// stay out of it. So do those that carry the values of a configuration: secret reveal, create and set.
var mcpTools = []mcpserver.Entry{
	{Command: "whoami"},
	{Command: "bu list"},
	{Command: "bu create", Kind: mcpserver.Write, Without: []string{"use"},
		Args: mcpArgs(mcpserver.Arg{Name: "name", Description: "the name of the business unit, 12 characters at most, written in capitals"})},
	{Command: "cluster list"},
	{Command: "cluster delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpserver.Arg{Name: "name", Description: "the name of the cluster, as cluster_list gives it"})},
	{Command: "target list"},
	{Command: "target create", Kind: mcpserver.Write},
	{Command: "target delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpserver.Arg{Name: "target", Description: "the target, by its name or its alias, as target_list gives it"})},
	{Command: "env list"},
	{Command: "env status"},
	{Command: "env create", Kind: mcpserver.Write, Without: []string{"use"}},
	{Command: "env delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpserver.Arg{Name: "environment", Description: "the environment, by its name or its alias, as env_list gives it"})},
	{Command: "service list"},
	{Command: "service status", Args: mcpArgs(mcpService)},
	{Command: "service activate", Kind: mcpserver.Write, Args: mcpArgs(mcpService)},
	{Command: "service set", Kind: mcpserver.Write, Args: mcpArgs(mcpService)},
	{Command: "service apply", Kind: mcpserver.Write, Args: mcpArgs(mcpService)},
	{Command: "service recycle", Kind: mcpserver.Destructive, Args: mcpArgs(mcpService)},
	{Command: "service delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpService)},
	{Command: "link list"},
	{Command: "link status", Args: mcpArgs(mcpLink)},
	{Command: "link create", Kind: mcpserver.Write, Args: mcpArgs(mcpserver.Arg{Name: "name", Description: "the name to give the private link"})},
	{Command: "link apply", Kind: mcpserver.Write, Args: mcpArgs(mcpLink)},
	{Command: "link delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpLink)},
	{Command: "policy list"},
	{Command: "policy status", Args: mcpArgs(mcpPolicy)},
	{Command: "policy create", Kind: mcpserver.Write, Args: mcpArgs(mcpserver.Arg{Name: "name", Description: "the name to give the network policy"})},
	{Command: "policy rules", Kind: mcpserver.Write, Args: mcpArgs(mcpPolicy, mcpserver.Arg{Name: "direction", Description: "ingress for the incoming rules, egress for the outgoing ones"})},
	{Command: "policy apply", Kind: mcpserver.Write, Args: mcpArgs(mcpPolicy)},
	{Command: "policy delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpPolicy)},
	{Command: "log destination list"},
	{Command: "log destination create", Kind: mcpserver.Write, Args: mcpArgs(mcpserver.Arg{Name: "kind", Description: "the kind of destination; default keeps the logs on the platform"})},
	{Command: "log flow list"},
	{Command: "log flow create", Kind: mcpserver.Write},
	{Command: "log destination delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpserver.Arg{Name: "name", Description: "the name of the destination of the logs"})},
	{Command: "log flow delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpserver.Arg{Name: "name", Description: "the name of the flow of logs"})},
	{Command: "capacity list", Args: mcpArgs(mcpReadPart)},
	{Command: "capacity show", Args: mcpArgs(mcpReadPart, mcpCapacity)},
	{Command: "capacity enable", Kind: mcpserver.Write, Args: mcpArgs(mcpPart, mcpCapacity)},
	{Command: "capacity disable", Kind: mcpserver.Destructive, Args: mcpArgs(mcpPart, mcpCapacity)},
	{Command: "app show", Args: mcpArgs(mcpAppPart)},
	{Command: "app workflow", Args: mcpArgs(mcpAppPart)},
	{Command: "app instances", Args: mcpArgs(mcpAppPart)},
	{Command: "app endpoints", Args: mcpArgs(mcpAppPart)},
	{Command: "app revisions", Args: mcpArgs(mcpAppPart)},
	{Command: "app deployments", Args: mcpArgs(mcpAppPart)},
	{Command: "app deployment", Args: mcpArgs(mcpAppPart, mcpserver.Arg{Name: "deployment", Description: "the name of the deployment, as app_deployments gives it"})},
	{Command: "project list"},
	{Command: "project templates"},
	{Command: "project create", Kind: mcpserver.Write, Always: []string{"no-fetch"}, Without: []string{"dir"},
		Args:        mcpArgs(mcpserver.Arg{Name: "name", Description: "the name to give the project: lowercase, starting with a letter or a digit, then letters, digits, dashes, dots and underscores, 100 characters at most"}),
		Description: mcpProjectCreate},
	{Command: "project files", Args: mcpArgs(mcpProject)},
	{Command: "project read", Args: mcpArgs(mcpProject, mcpserver.Arg{Name: "path", Description: "the path of the file in the project, as project_files gives it"})},
	{Command: "project write", Kind: mcpserver.Destructive, Trees: []string{"file"}, Args: mcpArgs(mcpProject), Description: mcpProjectWrite},
	{Command: "project releases", Args: mcpArgs(mcpProject)},
	{Command: "project release", Kind: mcpserver.Write, Without: []string{"notes-file"}, Args: mcpArgs(mcpProject)},
	{Command: "route init", Always: []string{"print"},
		Args:        mcpArgs(mcpserver.Arg{Name: "file", Description: "the name of the file the route is meant for, such as hello.yaml: it gives the id of the route", Optional: true}),
		Description: mcpRouteInit},
	{Command: "project catalog list", Text: true, Without: []string{"catalog-url", "refresh"}, Description: mcpCatalogList},
	{Command: "project catalog show", Text: true, Without: []string{"catalog-url", "refresh"},
		Args:        mcpArgs(mcpserver.Arg{Name: "name", Description: "the name of the component, kamelet or processor, as project_catalog_list gives it"}),
		Description: mcpCatalogShow},
	{Command: "project delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpProject)},
	{Command: "secret templates"},
	{Command: "secret template", Args: mcpArgs(mcpserver.Arg{Name: "template", Description: "the identifier of the template, as secret_templates gives it"})},
	{Command: "secret list"},
	{Command: "secret show", Args: mcpArgs(mcpSecret)},
	{Command: "secret distributions", Args: mcpArgs(mcpserver.Arg{Name: "name", Description: "the name of one configuration, to keep its distributions only", Optional: true})},
	{Command: "secret distribute", Kind: mcpserver.Write, Args: mcpArgs(mcpSecret)},
	{Command: "secret undistribute", Kind: mcpserver.Destructive, Args: mcpArgs(mcpSecret)},
	{Command: "secret delete", Kind: mcpserver.Destructive, Args: mcpArgs(mcpSecret)},
}

// mcpLocalTools are served by rmia mcp serve only, never by the hosted server: they reach the
// servers of the user over SSH, or read a file of the machine. --accept-new-host stays out: the
// key of a new server is checked by a person, in a terminal. rmia remote use changes the context
// of the machine and stays out too; the tools take host instead.
var mcpLocalTools = []mcpserver.Entry{
	{Command: "cluster create", Kind: mcpserver.Write},
	{Command: "remote init", Kind: mcpserver.Write},
	{Command: "remote list"},
	{Command: "remote cluster init", Kind: mcpserver.Write, Without: []string{"accept-new-host"}},
	{Command: "remote server add", Kind: mcpserver.Write, Without: []string{"accept-new-host"}},
	{Command: "remote private-link create", Kind: mcpserver.Write, Without: []string{"accept-new-host"}},
	{Command: "remote kubectl", Kind: mcpserver.Destructive, Without: []string{"accept-new-host"},
		Args: mcpArgs(mcpserver.Arg{Name: "arguments", Description: "the arguments of kubectl in one line, such as get pod -n kube-system"}),
		Description: `Runs kubectl on a k3s server of the user, over SSH: sudo k3s kubectl with the arguments given, on the server of host or on the current server of rmia remote. It answers what kubectl prints. It can change or delete what runs on the cluster: ask the user before a command that is not a read (get, describe, logs, top, version, api-resources). A command that waits for input or follows a stream (exec -it, edit, logs -f) does not work, and a file of -f is read on the server.

Needs:    a current server (rmia remote list marks it) or host; SSH access with a key.`},
}

// The objects deployed in an environment share their commands: one tool serves a command for
// all their kinds, so that ten kinds do not make ten times the tools.
var (
	mcpKinds = []mcpserver.Member{
		{Value: "integration", Command: "integration"},
		{Value: "integration-group", Command: "group"},
		{Value: "api-gateway", Command: "api gateway"},
		{Value: "api-upstream", Command: "api upstream"},
		{Value: "api-instance", Command: "api instance"},
		{Value: "api-auth-gateway", Command: "api auth-gateway"},
		{Value: "api-group", Command: "api group"},
		{Value: "stream-cluster", Command: "stream cluster"},
		{Value: "stream-user", Command: "stream user"},
		{Value: "stream-topic", Command: "stream topic"},
	}
	mcpGroupKinds = []mcpserver.Member{mcpKinds[1], mcpKinds[6]}
	mcpPlainKinds = append(append([]mcpserver.Member{mcpKinds[0]}, mcpKinds[2:6]...), mcpKinds[7:]...)
)

const mcpKindsAre = `the kind of object: integration (Camel routes run by RMIA Integration Engine), integration-group (integrations deployed together), api-gateway, api-upstream (a service an API calls), api-instance (a service published on a gateway), api-auth-gateway (gives tokens to the callers of the APIs), api-group (API instances deployed together), stream-cluster, stream-user and stream-topic (RMIA Event Streams, which must be active in the environment)`

// mcpFamily serves the command verb of each kind as one tool.
func mcpFamily(name, verb string, kind mcpserver.Kind, kinds []mcpserver.Member, title, description string, args ...mcpserver.Arg) mcpserver.Family {
	members := make([]mcpserver.Member, 0, len(kinds))
	for _, k := range kinds {
		members = append(members, mcpserver.Member{Value: k.Value, Command: k.Command + " " + verb})
	}
	return mcpserver.Family{
		Name: name, Title: title, Description: description, Kind: kind,
		KindDescription: mcpKindsAre, Args: args, Members: members,
	}
}

func mcpFamilies() []mcpserver.Family {
	optionalName := mcpserver.Arg{Name: "name", Description: "the name to give it; without one it gets the name the console proposes, which stream-cluster and stream-topic do not have", Optional: true}
	create := mcpFamily("resource_create", "create", mcpserver.Write, mcpKinds,
		"Create an integration, an API object or a messaging object in the environment",
		`Creates the object as the panel of the console does: the same checks, the same settings, the same policies added with it. The routes of an integration come inline (routes) or from a project (project, ref).

Needs:    the environment of whoami, or env.
Writes:   the object in the platform, bound to the environment. Nothing is deployed unless apply is true.
Again:    refused when the name is taken.
Next:     resource_apply, then resource_status.`, optionalName)
	create.Files = []string{"routes"}
	status := mcpFamily("resource_status", "status", mcpserver.Read, mcpKinds,
		"Show an integration, an API object or a messaging object as its page in the console",
		`Reads in one call what the detail page of the console shows: the state in the environment, the problems the platform reports, the step under way, the last revision, the components, the instances and the endpoints, with the conditions of the platform one by one.

Writes:   nothing.`, mcpName)
	status.Without = []string{"verbose"}
	set := mcpFamily("resource_set", "set", mcpserver.Write, mcpPlainKinds,
		"Change the settings of an integration, an API object or a messaging object",
		`The keys given replace those the object has, the others stay. Nothing is deployed until it is applied.

Writes:   the settings of the object.
Again:    safe.
Next:     resource_apply.`, mcpName)
	set.Files = []string{"routes"}
	return []mcpserver.Family{
		mcpFamily("resource_list", "list", mcpserver.Read, mcpKinds,
			"List the integrations, the API objects or the messaging objects of the environment",
			`Lists the objects of one kind in the environment, each with its state as the console reads it: a label and a signal.

Needs:    the environment of whoami, or env.
Writes:   nothing.`),
		status,
		create,
		set,
		mcpFamily("resource_apply", "apply", mcpserver.Write, mcpKinds,
			"Deploy an integration, an API object or a messaging object in the environment",
			`Deploys the object with the workflow of the environment, as from the console. With wait, follows the deployment until it settles and gives the state.

An integration is built from its source first. When its build succeeded and only the deployment failed, for a missing configuration for instance, last_build starts the image already built again, without building.

Writes:   a new revision of the object, deployed.
Again:    safe; every apply deploys a new revision, even with nothing changed. Refused while a
          deployment is under way, unless force is true.
Next:     resource_status.`, mcpName),
		mcpFamily("resource_recycle", "recycle", mcpserver.Destructive, mcpKinds,
			"Undeploy an integration, an API object or a messaging object, keeping its settings",
			`Undeploys the object from the environment, as the Undeploy entry of the console: what it runs is stopped and removed, its settings stay. Ask the user first.

When other deployed objects depend on it, nothing is undeployed and their list is given: show it to the user, and give yes only once they agree.

Again:    safe.
Next:     resource_apply to deploy it again, or resource_delete.`, mcpName),
		mcpFamily("resource_rollback", "rollback", mcpserver.Destructive, mcpKinds,
			"Deploy an earlier revision of an integration, an API object or a messaging object again",
			`Deploys an earlier revision again in the environment, with the settings it had. It replaces what runs: ask the user first. An integration built from a branch of a project is built again from what the branch holds now; from a release, from that release. The settings the console shows stay the last ones saved: the next resource_apply deploys those.

Needs:    the version of a revision, as app_revisions gives it.
Writes:   a deployment of the revision.
Again:    refused while that revision is the one deployed.
Next:     resource_status.`, mcpName, mcpserver.Arg{Name: "revision", Description: "the version of the revision, as app_revisions gives it"}),
		mcpFamily("resource_delete", "delete", mcpserver.Destructive, mcpKinds,
			"Delete an integration, an API object or a messaging object with its settings",
			`Deletes the object for good. As in the console, it is refused while the object is deployed in an environment: recycle it first. yes stands for the confirmation of the user: ask them before giving it.

Again:    refused: it no longer exists.`, mcpName),
		mcpFamily("resource_fields", "fields", mcpserver.Read, mcpPlainKinds,
			"List the settings an integration, an API object or a messaging object accepts",
			`Lists the fields of the form of the kind in the console, with their types, their defaults, whether they are required and the values a choice accepts. They are the keys of settings in resource_create and resource_set.

Writes:   nothing.
Next:     resource_create or resource_set.`),
		mcpFamily("resource_capacity_set", "capacity set", mcpserver.Write, mcpPlainKinds,
			"Enable a capacity of an object in the environment, or change its settings",
			`Enables the capacity for this environment, or replaces its settings, bound to the deploy step of the environment as the console binds it. capacity_list gives the capacities the object can have, capacity_show the settings of one. A capacity that does not exist for the object is refused.

Again:    safe: the settings are replaced.
Next:     resource_apply.`, mcpName, mcpCapacity),
		mcpFamily("resource_capacity_reset", "capacity reset", mcpserver.Destructive, mcpPlainKinds,
			"Take back the setting of a capacity made for the environment",
			`Removes what was set for this environment: the object has the capacity again as it is set for all environments, or not at all.

Again:    refused when nothing is set.
Next:     resource_apply.`, mcpName, mcpCapacity),
		mcpFamily("group_bind", "bind", mcpserver.Write, mcpGroupKinds,
			"Bind a group to the environment, so that it can be deployed there",
			`Binds an integration group or an API group to the environment, as the console does when a group is opened in another environment.

Again:    refused: it is bound already.
Next:     resource_apply.`, mcpName),
		mcpFamily("group_unbind", "unbind", mcpserver.Destructive, mcpGroupKinds,
			"Take a group out of the environment, with what it runs there",
			`Takes an integration group or an API group out of the environment, as the Remove environment entry of the console: what it runs there is removed with it. Ask the user first.

Again:    refused: it is not bound.`, mcpName),
	}
}

// NewSharedMCPServer builds one MCP server for every caller of the hosted server. The tools are
// read once from the commands; each call runs over the collaborators deps gives for its caller.
func NewSharedMCPServer(version, instructions string, deps func(context.Context, *mcp.CallToolRequest) (Deps, error)) (*mcp.Server, error) {
	roots := func(ctx context.Context, req *mcp.CallToolRequest) (mcpserver.Root, error) {
		d, err := deps(ctx, req)
		if err != nil {
			return nil, err
		}
		// The input is the protocol: nobody is there to answer a question.
		d.Prompt = nil
		d.MaxWait = mcpMaxWait
		return commandsFor(d), nil
	}
	return mcpserver.Shared(version, instructions, commandsFor(Deps{Version: version, MaxWait: mcpMaxWait}), roots, mcpTools, mcpFamilies())
}

// commandsFor builds the commands again for one tool call, printing to out.
func commandsFor(d Deps) mcpserver.Root {
	return func(out io.Writer, only string) *cobra.Command {
		d.Out, d.Err = out, io.Discard
		return rootOf(d, only)
	}
}

// mcpMaxWait keeps a call within what the applications of agents allow: some cut it at 230 seconds.
const mcpMaxWait = 3 * time.Minute

// NewMCPServer builds the MCP server of rmia mcp serve over the collaborators of the machine,
// with the tools that reach its servers over SSH.
func NewMCPServer(d Deps, instructions string) (*mcp.Server, error) {
	// The input is the protocol: nobody is there to answer a question.
	d.Prompt = nil
	d.MaxWait = mcpMaxWait
	return mcpserver.New(d.Version, instructions, commandsFor(d), append(append([]mcpserver.Entry{}, mcpTools...), mcpLocalTools...), mcpFamilies())
}

func newMCPCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Give an agent without a shell the commands of rmia, as MCP tools",
		Long: `Serves commands of rmia over the Model Context Protocol, for an agent that cannot run a
command itself. An agent with a shell runs rmia directly and needs none of it.`,
		Example: "  rmia mcp serve",
	}
	cmd.AddCommand(newMCPServeCommand(d))
	return cmd
}

func newMCPServeCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Serve the commands of rmia as MCP tools on the standard input and output",
		Long: `Runs an MCP server on the standard input and output, started by the agent's application
(its MCP settings name the command rmia and the arguments mcp serve). Each tool is one command
of rmia, named after it: service_status is rmia service status. Its description is the help of
the command, its input the arguments and the options, and it answers what -o json prints.

The tools create, read, change and delete targets, environments, their parts, integrations, the
objects of API Manager and of RMIA Event Streams, and they read and distribute configurations.
Each acts through the API of the platform and nothing else. The objects that share their commands
share their tools: resource_status takes a kind, such as integration or stream-topic. A tool
that deletes or takes something down says so to the application, which can ask before the call.

The commands that reach your servers over SSH are served too, by this server only and never by
the hosted one: remote_init, remote_list, remote_cluster_init, remote_server_add,
remote_private-link_create and remote_kubectl, with cluster_create, which reads a kubeconfig of
this machine. They take host, or act on the current server. A server not yet in known_hosts is
refused: check its key and accept it in a terminal (--accept-new-host).

rmia login, set-bu, set-env and remote use are not served, nor the commands that work on the
files of a project on the machine (project init, fetch, push): project_files, project_read and
project_write act on its repository instead. rmia secret reveal, create and set are not
served either: the values of a configuration do not pass through an agent.

Needs:    rmia login, done in a terminal; rmia set-bu and rmia set-env, or business_unit and env
          given on each call.
Writes:   what the commands called write; nothing on its own.
Prints:   the messages of the protocol, for the application and not for a person.
Again:    safe; each application starts its own server.`,
		Example: "  rmia mcp serve",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			server, err := NewMCPServer(d, mcpserver.Local)
			if err != nil {
				return err
			}
			return mcpserver.ServeStdio(cmd.Context(), server)
		},
	}
}
