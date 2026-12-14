package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Every command says what it does, how it is used, and what each of its options is for: the
// help is the manual of the CLI. A command added without it fails here.
func TestEveryCommandHasItsHelp(t *testing.T) {
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd.Name() == "help" || cmd.Name() == "completion" {
			return
		}
		path := cmd.CommandPath()
		if strings.TrimSpace(cmd.Short) == "" || strings.TrimSpace(cmd.Long) == "" {
			t.Errorf("%s: Short and Long are both needed", path)
		}
		if strings.TrimSpace(cmd.Example) == "" {
			t.Errorf("%s: no example", path)
		}
		for _, line := range strings.Split(cmd.Example, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "rmia ") {
				t.Errorf("%s: example %q does not start with rmia", path, line)
			}
		}
		cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if f.Name == "help" || f.Name == "version" {
				return
			}
			if strings.TrimSpace(f.Usage) == "" {
				t.Errorf("%s --%s: no description", path, f.Name)
			}
			_, required := f.Annotations[cobra.BashCompOneRequiredFlag]
			if required != strings.HasSuffix(f.Usage, "(required)") {
				t.Errorf("%s --%s: a required flag says so at the end of its description, and only it", path, f.Name)
			}
		})
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}
	walk(NewRootCommand(Deps{}))
}
