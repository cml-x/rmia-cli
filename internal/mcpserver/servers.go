package mcpserver

import "strings"

// Server names one of the servers the tools are divided between. A tool is declared once, with
// its server; the hosted server and rmia mcp serve both read that declaration.
type Server string

const (
	// All serves every tool.
	All Server = ""
	// Projects holds what reads and writes the code of a project.
	Projects Server = "projects"
	// Operations holds what acts on what is deployed in an environment, or watches it run.
	Operations Server = "operations"
	// Infra holds what configures the environments themselves and what they run on.
	Infra Server = "infra"
	// Common marks a tool every server offers. It is not a server.
	Common Server = "common"
)

// Servers are the servers the tools are divided between, All left out.
func Servers() []Server { return []Server{Projects, Operations, Infra} }

// known tells a server a tool may be declared in.
func (s Server) known() bool {
	return s == Common || s == Projects || s == Operations || s == Infra
}

// offers tells whether the server has the tools declared in another. It says what is shown, and
// gives no right: the API decides what the user may do.
func (s Server) offers(declared Server) bool {
	return s == All || declared == Common || s == declared
}

// Name is the short name of the server, the one to give it in an application.
func (s Server) Name() string {
	if s == All {
		return "rmia"
	}
	return "rmia-" + string(s)
}

// Title is the name of the server for a person.
func (s Server) Title() string {
	switch s {
	case Projects:
		return "RMIA Platform, projects"
	case Operations:
		return "RMIA Platform, operations"
	case Infra:
		return "RMIA Platform, infrastructure"
	}
	return "RMIA Platform"
}

// Path is where the hosted server serves it, from the root of its host.
func (s Server) Path() string {
	if s == All {
		return "/mcp"
	}
	return "/" + string(s) + "/mcp"
}

// about says what the server is for, and where the rest is.
func (s Server) about() string {
	switch s {
	case Projects:
		return `This server is for the code: it creates projects, reads and writes their files, searches the Camel catalog and publishes releases. It deploys nothing. A release is what to hand over: rmia-operations runs it in an environment.`
	case Operations:
		return `This server is for what runs in an environment: it creates, deploys, follows and takes down integrations, API objects and messaging objects, and makes configurations available to them. The code of a project is changed with rmia-projects. The environments themselves, their services, network and log routing are changed with rmia-infra; env_status shows their state here.`
	case Infra:
		return `This server is for the environments themselves and what they run on: business units, clusters, targets, environments, their services and capacities, private links, network policies and the routing of the logs. What it changes reaches everything an environment runs. Integrations, API objects and messaging objects are deployed with rmia-operations, and the code of a project is changed with rmia-projects.`
	}
	return `This server has every tool. They are also served by three smaller servers: rmia-projects for the code of the projects, rmia-operations for what runs in an environment, rmia-infra for the environments themselves.`
}

const (
	localContext = `They act with the rights of the user signed in on this machine, and what they create is what the console shows.

Call whoami first: it gives the business unit and the environment the other tools act in. business_unit and env change them for one call. If it answers "not signed in", ask the user to run rmia login in a terminal.`

	hostedContext = `They act with the rights of the signed-in user, and what they create is what the console shows.

Nothing is kept between two calls: give business_unit, the id of the business unit, on every call, and env, the name or the alias of the environment, on every call that acts in an environment. bu_list gives the business units of the organization: ask the user which one when they did not name it and there are several. env_list gives the environments of a business unit. whoami gives the user and the organization.`

	hostedAddresses = `The three smaller servers are at the same host: /projects/mcp, /operations/mcp and /infra/mcp.`

	otherServers = `When an answer names a tool this server does not have, it is on one of the other two.`

	states = `A state has a label and a signal: green ready, orange not ready, red failed, blue being prepared or deployed, gray not deployed or not activated (a service of the environment that is deploying is gray too).`

	writtenThenApplied = `A change is written first (%s) and reaches the cluster with the apply tool of the part.`

	resources = `Integrations, API objects and messaging objects go through the resource_ tools, with their kind.`

	beforeCreatingAUnit = `Ask the user before bu_create makes a business unit.`

	askFirst = `Ask the user before a tool that takes something down or removes it.`
)

// instructions are what a client reads of the server before it calls a tool.
func (s Server) instructions(hosted bool) string {
	context := localContext
	if hosted {
		context = hostedContext
	}
	about := s.about()
	switch {
	case s != All:
		about += " " + otherServers
	case hosted:
		about += " " + hostedAddresses
	}
	written := func(tools string) string { return strings.Replace(writtenThenApplied, "%s", tools, 1) }
	var rules []string
	switch s {
	case Projects:
		rules = []string{askFirst}
	case Operations:
		rules = []string{states, written("resource_set, resource_capacity_set"), resources, askFirst}
	case Infra:
		rules = []string{states, written("service_set, capacity_enable, policy_rules"), beforeCreatingAUnit, askFirst}
	default:
		rules = []string{states, written("service_set, capacity_enable, resource_set"), resources, beforeCreatingAUnit, askFirst}
	}
	return "These tools are commands of the rmia CLI of RMIA Platform. " + context + "\n\n" + about + "\n\n" + strings.Join(rules, " ")
}
