// Package remote runs commands on a host, over SSH in the CLI and with fakes in the tests.
package remote

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// Runner runs a shell command on a host and returns what it printed.
type Runner interface {
	Run(ctx context.Context, command string, stdin io.Reader) ([]byte, error)
}

// CommandError is a command that ended with a status other than 0.
type CommandError struct {
	ExitStatus int
	Stderr     string
}

func (e *CommandError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("the command on the host ended with status %d", e.ExitStatus)
	}
	return fmt.Sprintf("the command on the host ended with status %d: %s", e.ExitStatus, e.Stderr)
}

// Quote makes a value one word of a POSIX shell, whatever it holds.
func Quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

// AsRoot runs the commands through sudo, unless the user already is root. sudo -n fails at once
// where it would ask for a password, which the CLI cannot type.
func AsRoot(r Runner, user string) Runner {
	if user == "root" {
		return r
	}
	return sudo{r}
}

type sudo struct{ Runner }

func (s sudo) Run(ctx context.Context, command string, stdin io.Reader) ([]byte, error) {
	return s.Runner.Run(ctx, "sudo -n sh -c "+Quote(command), stdin)
}

func ReadFile(ctx context.Context, r Runner, file string) ([]byte, error) {
	return r.Run(ctx, "cat "+Quote(file), nil)
}

func FileExists(ctx context.Context, r Runner, file string) (bool, error) {
	out, err := r.Run(ctx, "if [ -e "+Quote(file)+" ]; then echo yes; else echo no; fi", nil)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "yes", nil
}

// WriteFile replaces a file whole, through a temporary file next to it.
func WriteFile(ctx context.Context, r Runner, file string, mode os.FileMode, content []byte) error {
	tmp := Quote(file + ".rmia-tmp")
	command := fmt.Sprintf("umask 077 && mkdir -p %s && cat > %s && chmod %o %s && mv %s %s",
		Quote(path.Dir(file)), tmp, mode.Perm(), tmp, tmp, Quote(file))
	_, err := r.Run(ctx, command, bytes.NewReader(content))
	return err
}
