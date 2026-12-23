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

// cliAddon is a command-line tool rmia installs, and some commands of which it passes on.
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
	// commands are the commands of the tool rmia passes on. The others are run with the tool
	// itself, so that a command of rmia never has the name of one of the tool.
	commands  []string
	uninstall func(goos string) string
}

var cliAddons = []cliAddon{camelAddon}

var camelAddon = cliAddon{
	name:    "camel",
	short:   "Camel CLI (Camel JBang): write and run Apache Camel routes on this machine",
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
	commands: []string{"init"},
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
		Short: "Install command-line tools, such as the Camel CLI",
		Long: `An addon is a command-line tool that rmia installs with its official script. Once camel is
enabled, rmia init hello.yaml writes a first route, as camel init hello.yaml does. The other
commands of the tool are run with the tool itself: camel run hello.yaml.`,
		Example: `  rmia addon list
  rmia addon enable camel
  rmia init hello.yaml`,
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
		Short: "Install a command-line tool, at the version the platform runs",
		Long: `Enables an addon on this machine. rmia checks what the tool needs (Java 21 or later for camel),
then installs it with its official script, downloaded from its project: camel.apache.org/install.sh,
or install.ps1 on Windows. The version is the one the platform runs, 4.22 for camel (the latest
release of that line), unless --version gives another.

From then on, rmia init hello.yaml runs camel init with the program the script installed, whatever
other copy is on the PATH. The other commands are those of the tool: camel run hello.yaml.

Needs:    for camel, Java 21 or later (JAVA_HOME or the PATH); access to camel.apache.org and
          Maven Central when it installs.
Writes:   the tool where its script puts it (~/.local/bin/camel, or %LOCALAPPDATA%\Apache Camel);
          the addon in ~/.rmia/addons/addons.json.
Prints:   what the script prints, then where the program is.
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
			fmt.Fprintf(w, "%s is enabled: %s\n", addon.name, program)
			for _, name := range addon.commands {
				fmt.Fprintf(w, "rmia %s runs %s %s; run its other commands with %s itself\n", name, addon.name, name, addon.name)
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
		Short: "Stop using a command-line tool from rmia; the tool stays installed",
		Long: `Disables an addon: rmia no longer runs the tool, so rmia init is refused. The tool stays installed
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

// addAddonCommands adds the commands rmia passes on to its addons. Those of an addon that is not
// enabled are there too, to refuse and say how to enable it.
func addAddonCommands(root *cobra.Command, d Deps) {
	if d.Home == "" && d.AddonFile == nil {
		return
	}
	c, err := d.addonFile().Load()
	if err != nil {
		return
	}
	for _, addon := range cliAddons {
		enabled, ok := c.Of(addon.name)
		for _, name := range addon.commands {
			if ok {
				root.AddCommand(passOn(d, addon, enabled.Program, name))
			} else {
				root.AddCommand(refuse(addon, name))
			}
		}
	}
}

func refuse(addon cliAddon, name string) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(*cobra.Command, []string) error {
			return fmt.Errorf("rmia %s is a command of the addon %s, which is not enabled on this machine: run rmia addon enable %s first", name, addon.name, addon.name)
		},
	}
}

func passOn(d Deps, addon cliAddon, program, name string) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Short:              fmt.Sprintf("Run %s %s (addon %s)", addon.name, name, addon.name),
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.programs().Run(cmd.Context(), program, append([]string{name}, args...), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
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
