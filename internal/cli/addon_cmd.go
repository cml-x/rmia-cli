package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/config"
)

// Programs runs the programs of the machine: the tools of the addons and their installers.
type Programs interface {
	LookPath(name string) (string, error)
	// Output runs a program and gives what it printed, on both outputs.
	Output(ctx context.Context, program string, args ...string) ([]byte, error)
	// Run runs a program on the input and outputs given; a status other than 0 is an ExitCode.
	Run(ctx context.Context, program string, args []string, in io.Reader, out, errOut io.Writer) error
	Download(ctx context.Context, url string) ([]byte, error)
}

// ExitCode is the status a program run for an addon ended with; rmia ends with it too.
type ExitCode int

func (e ExitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// cliAddon is a command-line tool rmia installs and whose commands it passes on.
type cliAddon struct {
	name, short string
	// version is the version installed when --version is not given: the one the platform runs.
	version string
	// java is the lowest version of Java the tool runs on; 0 when it needs none.
	java int
	// installer gives the address of the official install script for the system, and how to run
	// it from a file, with a version or without.
	installer func(goos string) (url string, run func(file, version string) (string, []string))
	// places are where the installer puts the program, when it is not on the PATH.
	places func(goos string) []string
	// commands are the commands of the tool rmia passes on without its name.
	commands  []string
	uninstall func(goos string) string
}

var cliAddons = []cliAddon{camelAddon}

var camelAddon = cliAddon{
	name:    "camel",
	short:   "Camel CLI (Camel JBang): write, run and follow Apache Camel routes on this machine",
	version: "4.22",
	java:    21,
	installer: func(goos string) (string, func(file, version string) (string, []string)) {
		if goos == "windows" {
			return "https://camel.apache.org/install.ps1", func(file, version string) (string, []string) {
				args := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", file}
				if version != "" {
					args = append(args, "-Version", version)
				}
				return "powershell", args
			}
		}
		return "https://camel.apache.org/install.sh", func(file, version string) (string, []string) {
			args := []string{file}
			if version != "" {
				args = append(args, "--version", version)
			}
			return "sh", args
		}
	},
	places: func(goos string) []string {
		if goos == "windows" {
			return []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Apache Camel", "bin", "camel.cmd")}
		}
		home, _ := os.UserHomeDir()
		return []string{filepath.Join(home, ".local", "bin", "camel")}
	},
	commands: []string{
		"ask", "catalog", "cmd", "completion", "config", "debug", "dependency", "dev", "dirty", "doc",
		"doctor", "edit", "eval", "explain", "export", "generate", "get", "harden", "hawtio", "infra",
		"init", "jolokia", "kubernetes", "log", "mcp", "nano", "overview", "plugin", "ps", "restart",
		"run", "sbom", "script", "self-update", "semantic", "shell", "status", "stop", "test", "top",
		"trace", "transform", "tui", "update", "validate", "version", "wrapper",
	},
	uninstall: func(goos string) string {
		if goos == "windows" {
			return `Remove-Item -Recurse -Force "$env:LOCALAPPDATA\Apache Camel"`
		}
		return `rm -f ~/.local/bin/camel && rm -rf "${XDG_DATA_HOME:-$HOME/.local/share}/camel-cli"`
	},
}

func cliAddonOf(name string) (cliAddon, error) {
	names := make([]string, len(cliAddons))
	for i, a := range cliAddons {
		if a.name == name {
			return a, nil
		}
		names[i] = a.name
	}
	return cliAddon{}, fmt.Errorf("no addon %s: the addons are %s", name, strings.Join(names, ", "))
}

func (d Deps) programs() Programs {
	if d.Programs != nil {
		return d.Programs
	}
	return osPrograms{}
}

func newCLIAddonCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "addon",
		Short: "Install command-line tools, such as the Camel CLI, and run their commands through rmia",
		Long: `An addon is a command-line tool that rmia installs with its official script and whose commands
it passes on: once camel is enabled, rmia run hello.yaml is camel run hello.yaml. A command of the
tool that rmia has too (log, version, config, completion, mcp) stays the one of rmia: run it with
the name of the addon, rmia camel log. rmia <addon> <command> runs any command of the tool.`,
		Example: `  rmia addon list
  rmia addon enable camel
  rmia init hello.yaml
  rmia run hello.yaml
  rmia camel log`,
	}
	cmd.AddCommand(newAddonListCommand(d), newAddonEnableCommand(d), newAddonDisableCommand(d))
	return cmd
}

func newAddonListCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the addons rmia can install, and those enabled on this machine",
		Long: `Lists the addons rmia can install, whether each is enabled on this machine, and the program rmia
runs for it.

Needs:    nothing.
Writes:   nothing.
Prints:   one line per addon: name, state, program, what it is.`,
		Example: "  rmia addon list",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := d.addonFile().Load()
			if err != nil {
				return err
			}
			w := table(cmd.OutOrStdout())
			fmt.Fprintln(w, "NAME\tSTATE\tPROGRAM\tWHAT IT IS")
			for _, a := range cliAddons {
				state, program := "disabled", "-"
				if enabled, ok := c.Of(a.name); ok {
					state, program = "enabled", enabled.Program
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", a.name, state, program, a.short)
			}
			return w.Flush()
		},
	}
}

func newAddonEnableCommand(d Deps) *cobra.Command {
	var version string
	cmd := &cobra.Command{
		Use:   "enable <addon>",
		Short: "Install a command-line tool, if needed, and run its commands through rmia",
		Long: `Enables an addon on this machine. rmia checks what the tool needs (Java 21 or later for camel),
then installs it with its official script, downloaded from its project: camel.apache.org/install.sh,
or install.ps1 on Windows. The version is the one the platform runs, 4.22 for camel (the latest
release of that line), unless --version gives another. rmia then runs the program the script
installed, whatever other copy of the tool is on the PATH.

From then on, the commands of the tool run as commands of rmia: rmia init hello.yaml, rmia run
hello.yaml, rmia ps. Those that rmia has too (log, version, config, completion, mcp) take the
name of the addon: rmia camel log.

Needs:    for camel, Java 21 or later (JAVA_HOME or the PATH); access to camel.apache.org and
          Maven Central when it installs.
Writes:   the tool where its script puts it (~/.local/bin/camel, or %LOCALAPPDATA%\Apache Camel);
          the addon in ~/.rmia/addons/addons.json.
Prints:   what the script prints, then the program rmia runs and how to call its commands.
Again:    safe; the script keeps a version already installed and moves within the line of 4.22.`,
		Example: `  rmia addon enable camel
  rmia addon enable camel --version 4.22.2`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			addon, err := cliAddonOf(args[0])
			if err != nil {
				return err
			}
			p := d.programs()
			if err := checkJava(cmd.Context(), p, addon); err != nil {
				return err
			}
			if version == "" {
				version = addon.version
			}
			if err := install(cmd, p, addon, version); err != nil {
				return err
			}
			program := findProgram(p, addon)
			if program == "" {
				return fmt.Errorf("the script of %s ended, but %s is neither in %s nor on the PATH", addon.name, addon.name, strings.Join(addon.places(runtime.GOOS), ", "))
			}
			if _, err := d.addonFile().Update(cmd.Context(), func(c *config.Addons) {
				kept := c.Enabled[:0]
				for _, a := range c.Enabled {
					if a.Name != addon.name {
						kept = append(kept, a)
					}
				}
				c.Enabled = append(kept, config.Addon{Name: addon.name, Program: program})
			}); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "%s is enabled: rmia runs %s\n", addon.name, program)
			fmt.Fprintf(w, "Run its commands as commands of rmia, such as: rmia init hello.yaml, rmia run hello.yaml\n")
			if shared := sharedCommands(addon); len(shared) > 0 {
				example := shared[0]
				for _, name := range shared {
					if name == "log" {
						example = name
					}
				}
				fmt.Fprintf(w, "%s stay those of rmia: run them as rmia %s %s\n", strings.Join(shared, ", "), addon.name, example)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "version to install, such as 4.22.2 or LTS (default the version the platform runs: 4.22 for camel)")
	return cmd
}

func newAddonDisableCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "disable <addon>",
		Short: "Stop running the commands of a tool through rmia; the tool stays installed",
		Long: `Disables an addon: rmia no longer passes on the commands of the tool. The tool stays installed
and keeps working on its own; the command to remove it is printed.

Needs:    nothing.
Writes:   the addon out of ~/.rmia/addons/addons.json; nothing else.
Prints:   that the addon is disabled, and how to remove the tool.
Again:    safe.`,
		Example: "  rmia addon disable camel",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			addon, err := cliAddonOf(args[0])
			if err != nil {
				return err
			}
			var was config.Addon
			if _, err := d.addonFile().Update(cmd.Context(), func(c *config.Addons) {
				kept := c.Enabled[:0]
				for _, a := range c.Enabled {
					if a.Name == addon.name {
						was = a
						continue
					}
					kept = append(kept, a)
				}
				c.Enabled = kept
			}); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if was.Name == "" {
				fmt.Fprintf(w, "%s was not enabled\n", addon.name)
				return nil
			}
			fmt.Fprintf(w, "%s is disabled. %s stays installed; to remove it:\n  %s\n", addon.name, was.Program, addon.uninstall(runtime.GOOS))
			return nil
		},
	}
}

// addAddonCommands adds the commands of the addons: rmia <addon> for all of them, and the
// commands neither rmia nor another enabled addon has, without the name. The commands of an addon
// that is not enabled are there too, to refuse and say how to enable it.
func addAddonCommands(root *cobra.Command, d Deps) {
	if d.Home == "" && d.AddonFile == nil {
		return
	}
	c, err := d.addonFile().Load()
	if err != nil {
		return
	}
	taken := map[string]bool{"help": true, "completion": true}
	for _, cmd := range root.Commands() {
		taken[cmd.Name()] = true
		for _, alias := range cmd.Aliases {
			taken[alias] = true
		}
	}
	claims := map[string]int{}
	for _, addon := range cliAddons {
		if _, ok := c.Of(addon.name); ok {
			for _, name := range addon.commands {
				claims[name]++
			}
		}
	}
	disabled := map[string][]string{}
	for _, addon := range cliAddons {
		if taken[addon.name] {
			continue
		}
		enabled, ok := c.Of(addon.name)
		if !ok {
			root.AddCommand(refuse(addon.name, []string{addon.name}))
			for _, name := range addon.commands {
				if !taken[name] && claims[name] == 0 {
					disabled[name] = append(disabled[name], addon.name)
				}
			}
			continue
		}
		root.AddCommand(passOn(d, addon, enabled.Program, addon.name, nil, false))
		for _, name := range addon.commands {
			if !taken[name] && claims[name] == 1 {
				root.AddCommand(passOn(d, addon, enabled.Program, name, []string{name}, true))
			}
		}
	}
	for name, addons := range disabled {
		root.AddCommand(refuse(name, addons))
	}
}

// refuse is a command of addons that are not enabled: it says which one to enable.
func refuse(name string, addons []string) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(*cobra.Command, []string) error {
			if len(addons) == 1 {
				return fmt.Errorf("rmia %s is a command of the addon %s, which is not enabled on this machine: run rmia addon enable %s first", name, addons[0], addons[0])
			}
			return fmt.Errorf("rmia %s is a command of the addons %s, none enabled on this machine: enable one with rmia addon enable <addon>", name, strings.Join(addons, ", "))
		},
	}
}

func passOn(d Deps, addon cliAddon, program, use string, first []string, hidden bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:                use,
		Short:              fmt.Sprintf("Run %s %s (addon %s)", addon.name, strings.Join(first, " "), addon.name),
		Hidden:             hidden,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.programs().Run(cmd.Context(), program, append(append([]string{}, first...), args...), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	if first == nil {
		cmd.Use = use + " <command of " + addon.name + ">"
		cmd.Short = fmt.Sprintf("Run any command of the addon %s, such as rmia %s log", addon.name, addon.name)
	}
	return cmd
}

// sharedCommands are the commands of an addon that rmia has too, which take the name of the addon.
func sharedCommands(addon cliAddon) []string {
	root := map[string]bool{"help": true, "completion": true}
	for _, name := range topNames() {
		root[name] = true
	}
	var shared []string
	for _, name := range addon.commands {
		if root[name] {
			shared = append(shared, name)
		}
	}
	sort.Strings(shared)
	return shared
}

var javaVersion = regexp.MustCompile(`version "(\d+)(?:\.(\d+))?`)

func checkJava(ctx context.Context, p Programs, addon cliAddon) error {
	if addon.java == 0 {
		return nil
	}
	java := ""
	if home := os.Getenv("JAVA_HOME"); home != "" {
		candidate := filepath.Join(home, "bin", "java")
		if runtime.GOOS == "windows" {
			candidate += ".exe"
		}
		if _, err := os.Stat(candidate); err == nil {
			java = candidate
		}
	}
	if java == "" {
		found, err := p.LookPath("java")
		if err != nil {
			return fmt.Errorf("%s needs Java %d or later, and there is none in JAVA_HOME nor on the PATH", addon.name, addon.java)
		}
		java = found
	}
	out, err := p.Output(ctx, java, "-version")
	if err != nil {
		return fmt.Errorf("%s -version: %w", java, err)
	}
	m := javaVersion.FindStringSubmatch(string(out))
	if m == nil {
		return fmt.Errorf("the version of %s cannot be read from: %s", java, strings.TrimSpace(string(out)))
	}
	major, _ := strconv.Atoi(m[1])
	if major == 1 && m[2] != "" {
		major, _ = strconv.Atoi(m[2])
	}
	if major < addon.java {
		return fmt.Errorf("%s needs Java %d or later; %s is Java %d", addon.name, addon.java, java, major)
	}
	return nil
}

// findProgram finds the program where the script of the addon puts it, then on the PATH.
func findProgram(p Programs, addon cliAddon) string {
	for _, place := range addon.places(runtime.GOOS) {
		if _, err := os.Stat(place); err == nil {
			return place
		}
	}
	if found, err := p.LookPath(addon.name); err == nil {
		return found
	}
	return ""
}

func install(cmd *cobra.Command, p Programs, addon cliAddon, version string) error {
	url, runner := addon.installer(runtime.GOOS)
	fmt.Fprintf(cmd.ErrOrStderr(), "Installing %s with %s\n", addon.name, url)
	script, err := p.Download(cmd.Context(), url)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp("", "rmia-"+addon.name+"-*"+filepath.Ext(url))
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(script); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	shell, args := runner(file.Name(), version)
	if err := p.Run(cmd.Context(), shell, args, nil, cmd.ErrOrStderr(), cmd.ErrOrStderr()); err != nil {
		return fmt.Errorf("the install script of %s failed: %w", addon.name, err)
	}
	return nil
}

type osPrograms struct{}

func (osPrograms) LookPath(name string) (string, error) { return exec.LookPath(name) }

func (osPrograms) Output(ctx context.Context, program string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, program, args...).CombinedOutput()
}

// Run leaves the program alone on an interruption: it gets the Ctrl+C of the terminal itself,
// as when run without rmia, and rmia waits for it to end.
func (osPrograms) Run(_ context.Context, program string, args []string, in io.Reader, out, errOut io.Writer) error {
	c := exec.Command(program, args...)
	c.Stdin, c.Stdout, c.Stderr = in, out, errOut
	err := c.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return ExitCode(exit.ExitCode())
	}
	return err
}

func (osPrograms) Download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}
