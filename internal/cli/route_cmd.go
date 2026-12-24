package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

const routeFrom = "timer:tick?period=10000"

func newRouteCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "route",
		Short: "Write Camel routes in the YAML DSL, from nothing or from a contract",
		Long: `Routes are the code an integration runs: Apache Camel routes, here in the YAML DSL. rmia route init
writes one on this machine and sends nothing to the platform; rmia integration create --routes
sends it. rmia route from-schema adds to a project the routes that serve an OpenAPI contract.`,
		Example: `  rmia route init
  rmia route init orders.yaml --from "kafka:orders?brokers=bus:9092"
  rmia route from-schema shop orders`,
	}
	cmd.AddCommand(newRouteInitCommand(d), newRouteFromSchemaCommand(d))
	return cmd
}

func newRouteInitCommand(d Deps) *cobra.Command {
	var from, id string
	var print bool
	cmd := &cobra.Command{
		Use:   "init [<file>]",
		Short: "Write a basic route in the YAML DSL, ready to run",
		Long: `Writes a route that runs as it is: it starts from --from and logs the body of each message.
From a timer, the default, it first sets the body to a greeting, so that the log of the
integration shows a line at each tick. The file is routes.yaml unless given; an existing file
is not overwritten. The id of the route is the name of the file without its extension when a
file is given, else it is named after the endpoint (timer-tick for the timer). With --print the route is printed and no file is written.

Needs:    nothing: the platform is not called.
Writes:   the file, or nothing with --print.
Prints:   the file written, or the route with --print.
Again:    refused: the file exists.
Next:     change the route, then rmia integration create <name> --routes <file> --apply.`,
		Example: `  rmia route init
  rmia route init hello.yaml
  rmia route init orders.yaml --from "kafka:orders?brokers=bus:9092" --id orders-in
  rmia route init --print`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			file := "routes.yaml"
			if len(args) == 1 {
				file = args[0]
			}
			switch {
			case id != "":
			case len(args) == 1:
				id = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
			default:
				id = routeIDOf(from)
			}
			route := basicRoute(id, from)
			w := cmd.OutOrStdout()
			if print {
				_, err := fmt.Fprint(w, route)
				return err
			}
			f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%s exists: give another file, or remove it first", file)
			}
			if err != nil {
				return err
			}
			if _, err := f.WriteString(route); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			fmt.Fprintf(w, "Route %s written in %s\nRun it with: rmia integration create %s --routes %s --apply\n", id, file, id, file)
			return nil
		},
	}
	cmd.Flags().StringVar(&from, "from", routeFrom, "endpoint the route starts from, as a Camel URI")
	cmd.Flags().StringVar(&id, "id", "", "id of the route (default: the name of the file without its extension)")
	cmd.Flags().BoolVar(&print, "print", false, "print the route instead of writing a file")
	return cmd
}

// routeIDOf names a route after the endpoint it starts from: timer:tick?period=10000 is timer-tick.
func routeIDOf(from string) string {
	endpoint, _, _ := strings.Cut(from, "?")
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(endpoint) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	if id := strings.TrimSuffix(b.String(), "-"); id != "" {
		return id
	}
	return "route"
}

// basicRoute is a route of the YAML DSL that starts from an endpoint and logs each body; from a
// timer, whose messages have no body, it sets one first. It is in the full notation: Camel warns
// about the compact one.
func basicRoute(id, from string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- route:\n    id: %s\n    from:\n      uri: %s\n      steps:\n", strconv.Quote(id), strconv.Quote(from))
	if strings.HasPrefix(from, "timer:") {
		fmt.Fprintf(&b, "        - setBody:\n            expression:\n              constant:\n                expression: %s\n", strconv.Quote("Hello from "+id))
	}
	b.WriteString("        - log:\n            message: \"${body}\"\n")
	return b.String()
}
