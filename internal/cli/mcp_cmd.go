package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

var (
	mcpService  = mcpserver.Arg{Name: "service", Description: "the service: integration-engine, event-streams, logging or secret-service"}
	mcpLink     = mcpserver.Arg{Name: "name", Description: "the name of the private link, as link_list gives it"}
	mcpPolicy   = mcpserver.Arg{Name: "name", Description: "the name of the network policy, as policy_list gives it"}
	mcpPart     = mcpserver.Arg{Name: "part", Description: "the part of the environment, as <kind>/<name>: service/<service>, link/<link>, policy/<policy> or destination/<name>"}
	mcpCapacity = mcpserver.Arg{Name: "capacity", Description: "the identifier of the capacity, as capacity_list gives it"}
)

// mcpTools are the commands an agent reaches through MCP. The commands that sign in, that
// change the context of the machine or that reach a server over SSH stay out of it.
var mcpTools = []mcpserver.Entry{
	{Command: "whoami"},
	{Command: "cluster list"},
	{Command: "target list"},
	{Command: "env list"},
	{Command: "env status"},
	{Command: "service list"},
	{Command: "service status", Args: []mcpserver.Arg{mcpService}},
	{Command: "service set", Kind: mcpserver.Write, Args: []mcpserver.Arg{mcpService}},
	{Command: "service apply", Kind: mcpserver.Write, Args: []mcpserver.Arg{mcpService}},
	{Command: "service recycle", Kind: mcpserver.Destructive, Args: []mcpserver.Arg{mcpService}},
	{Command: "link list"},
	{Command: "link status", Args: []mcpserver.Arg{mcpLink}},
	{Command: "link apply", Kind: mcpserver.Write, Args: []mcpserver.Arg{mcpLink}},
	{Command: "policy list"},
	{Command: "policy status", Args: []mcpserver.Arg{mcpPolicy}},
	{Command: "policy apply", Kind: mcpserver.Write, Args: []mcpserver.Arg{mcpPolicy}},
	{Command: "capacity list", Args: []mcpserver.Arg{mcpPart}},
	{Command: "capacity show", Args: []mcpserver.Arg{mcpPart, mcpCapacity}},
	{Command: "capacity enable", Kind: mcpserver.Write, Args: []mcpserver.Arg{mcpPart, mcpCapacity}},
	{Command: "capacity disable", Kind: mcpserver.Destructive, Args: []mcpserver.Arg{mcpPart, mcpCapacity}},
	{Command: "app show", Args: []mcpserver.Arg{mcpPart}},
	{Command: "app workflow", Args: []mcpserver.Arg{mcpPart}},
	{Command: "app instances", Args: []mcpserver.Arg{mcpPart}},
	{Command: "app endpoints", Args: []mcpserver.Arg{mcpPart}},
	{Command: "project list"},
}

// commandsFor builds the commands again for one tool call, printing to out.
func commandsFor(d Deps) mcpserver.Root {
	return func(out io.Writer) *cobra.Command {
		d.Out, d.Err = out, io.Discard
		return NewRootCommand(d)
	}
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

The tools read and change environments and their parts: lists, states, settings, apply,
capacities, and the application behind a part. A tool that takes something down says so to the
application, which can ask before the call. rmia login, set-bu, set-env and the commands that
reach a server over SSH are not served.

Needs:    rmia login, done in a terminal; rmia set-bu and rmia set-env, or business_unit and env
          given on each call.
Writes:   what the commands called write; nothing on its own.
Prints:   the messages of the protocol, for the application and not for a person.
Again:    safe; each application starts its own server.`,
		Example: "  rmia mcp serve",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			server, err := mcpserver.New(d.Version, commandsFor(d), mcpTools)
			if err != nil {
				return err
			}
			return mcpserver.ServeStdio(cmd.Context(), server)
		},
	}
}
