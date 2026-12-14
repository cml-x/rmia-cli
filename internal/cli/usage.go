package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// The help of a command that has commands lists each with its arguments, as it is typed:
// status <name>, not status.
const usageTemplate = `Usage:{{if and .Runnable (not .HasAvailableSubCommands)}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

Available Commands:{{range .Commands}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Use (usePadding .)}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global Flags:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`

func init() {
	cobra.AddTemplateFunc("usePadding", func(c *cobra.Command) int {
		width := 11
		if c.HasParent() {
			for _, sibling := range c.Parent().Commands() {
				if sibling.IsAvailableCommand() {
					width = max(width, len(sibling.Use)+2)
				}
			}
		}
		return width
	})
}

// withUsage sets the help of every command, and makes its errors of use say what is missing
// and how the command is written.
func withUsage(root *cobra.Command) {
	root.SetUsageTemplate(usageTemplate)
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error { return usageError(cmd, err.Error()) })
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd.Args != nil {
			check := cmd.Args
			cmd.Args = func(c *cobra.Command, args []string) error {
				if check(c, args) == nil {
					return nil
				}
				return argumentsError(c, args)
			}
		}
		if cmd.HasSubCommands() && cmd.Run == nil && cmd.RunE == nil {
			cmd.RunE = func(c *cobra.Command, args []string) error {
				if len(args) == 0 {
					return c.Help()
				}
				return usageError(c, fmt.Sprintf("%s has no command %q", c.CommandPath(), args[0]))
			}
		}
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

// Execute runs the command line, and gives the errors of use with what the command needs.
func Execute(ctx context.Context, root *cobra.Command) error {
	cmd, err := root.ExecuteContextC(ctx)
	if err != nil && cmd != nil && strings.HasPrefix(err.Error(), "required flag(s)") {
		return requiredFlagsError(cmd)
	}
	return err
}

// argumentsOf reads the arguments of a command from its use line: <name> is required,
// [<name>] is optional, ... repeats the last one.
func argumentsOf(use string) (required, optional []string, repeats bool) {
	for _, word := range strings.Fields(use)[1:] {
		switch {
		case strings.HasPrefix(word, "["):
			optional = append(optional, strings.Trim(word, "[]."))
		case strings.HasPrefix(word, "<"):
			required = append(required, strings.TrimRight(word, "."))
		}
		if strings.HasSuffix(word, "...") || strings.HasSuffix(word, "...]") {
			repeats = true
		}
	}
	return required, optional, repeats
}

func argumentsError(cmd *cobra.Command, args []string) error {
	required, optional, repeats := argumentsOf(cmd.Use)
	var problem string
	switch {
	case len(args) < len(required):
		missing := required[len(args):]
		problem = fmt.Sprintf("%s needs %s", cmd.CommandPath(), strings.Join(missing, " and "))
		if lister := listerOf(cmd); lister != "" && containsName(missing) {
			problem += fmt.Sprintf("; %s gives the names", lister)
		}
	case !repeats:
		most := len(required) + len(optional)
		extra := args[min(most, len(args)):]
		if most == 0 {
			problem = fmt.Sprintf("%s takes no argument, and was given %s", cmd.CommandPath(), quoted(extra))
		} else {
			problem = fmt.Sprintf("%s takes at most %d argument(s), and was also given %s", cmd.CommandPath(), most, quoted(extra))
		}
	default:
		problem = fmt.Sprintf("the arguments of %s are not right", cmd.CommandPath())
	}
	return usageError(cmd, problem)
}

func requiredFlagsError(cmd *cobra.Command) error {
	var missing, names, usages []string
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if _, required := f.Annotations[cobra.BashCompOneRequiredFlag]; required && !f.Changed {
			missing = append(missing, "--"+f.Name)
			names = append(names, fmt.Sprintf("--%s %s", f.Name, f.Value.Type()))
			usages = append(usages, strings.TrimSuffix(f.Usage, " (required)"))
		}
	})
	width := 0
	for _, n := range names {
		width = max(width, len(n))
	}
	lines := make([]string, len(names))
	for i := range names {
		lines[i] = fmt.Sprintf("  %-*s  %s", width, names[i], usages[i])
	}
	if len(missing) == 0 {
		return errors.New("a required option is missing")
	}
	return usageError(cmd, fmt.Sprintf("%s needs %s:\n%s", cmd.CommandPath(), strings.Join(missing, " and "), strings.Join(lines, "\n")))
}

// usageError is the problem, then how the command is written, with its examples.
func usageError(cmd *cobra.Command, problem string) error {
	var b strings.Builder
	b.WriteString(problem)
	if cmd.HasAvailableSubCommands() {
		b.WriteString("\n\nUsage:\n  " + cmd.CommandPath() + " <command>")
	} else {
		b.WriteString("\n\nUsage:\n  " + cmd.UseLine())
	}
	if cmd.HasAvailableSubCommands() {
		b.WriteString("\n\nCommands:")
		for _, sub := range cmd.Commands() {
			if sub.IsAvailableCommand() {
				fmt.Fprintf(&b, "\n  %s %s", cmd.CommandPath(), sub.Use)
			}
		}
	}
	if example := strings.TrimRight(cmd.Example, "\n"); example != "" {
		b.WriteString("\n\nExamples:\n" + example)
	}
	fmt.Fprintf(&b, "\n\nAll the options: %s --help", cmd.CommandPath())
	return errors.New(b.String())
}

// listerOf is the command that lists what the command takes by name: rmia integration list for
// rmia integration status.
func listerOf(cmd *cobra.Command) string {
	if !cmd.HasParent() || cmd.Name() == "list" {
		return ""
	}
	for _, sibling := range cmd.Parent().Commands() {
		if sibling.Name() == "list" {
			return sibling.CommandPath()
		}
	}
	return ""
}

func containsName(args []string) bool {
	for _, a := range args {
		if strings.Contains(a, "name") {
			return true
		}
	}
	return false
}

func quoted(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = fmt.Sprintf("%q", a)
	}
	return strings.Join(q, " ")
}
