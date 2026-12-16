package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/remote"
)

func newRemoteKubectlCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "kubectl [--host <host>] <arguments of kubectl>",
		Short: "Run kubectl on a k3s server, over SSH",
		Long: `Runs sudo k3s kubectl with the arguments given on the current server of rmia remote use, or on
the one of --host, given before the arguments of kubectl. It prints what kubectl prints. The API
of the cluster is open to the hub only, so kubectl runs on the server itself, which knows its
cluster: no kubeconfig is needed on this machine.

Every argument after the command goes to kubectl as it is. A command that waits for input or
follows a stream (exec -it, edit, logs -f) does not work here, and a file given with -f is read
on the server.

Needs:    a current server (rmia remote use) or --host; SSH access to it with a key.
Writes:   what the kubectl command writes on the cluster.
Prints:   the server it acts on, on the error output, then what kubectl prints.`,
		Example: `  rmia remote kubectl get node
  rmia remote kubectl get configmap -n kube-system
  rmia remote kubectl --host 198.51.100.20 get pod -A`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help")) {
				return cmd.Help()
			}
			var ssh sshFlags
			switch {
			case args[0] == "--host" && len(args) > 1:
				ssh.host, args = args[1], args[2:]
			case strings.HasPrefix(args[0], "--host="):
				ssh.host, args = strings.TrimPrefix(args[0], "--host="), args[1:]
			}
			if len(args) == 0 {
				return errors.New("give the arguments of kubectl, such as: rmia remote kubectl get node")
			}
			target, err := ssh.resolve(cmd, d)
			if err != nil {
				return err
			}
			session, err := d.Dialer.Dial(cmd.Context(), target)
			if err != nil {
				return err
			}
			defer session.Close()
			words := make([]string, len(args))
			for i, arg := range args {
				words[i] = remote.Quote(arg)
			}
			out, err := remote.AsRoot(session, target.User).Run(cmd.Context(), "k3s kubectl "+strings.Join(words, " "), nil)
			cmd.OutOrStdout().Write(out)
			return err
		},
	}
}

func newRemoteUseCommand(d Deps) *cobra.Command {
	var ssh sshFlags
	cmd := &cobra.Command{
		Use:   "use <host>",
		Short: "Choose the server the commands of rmia remote act on without --host",
		Long: `Makes a server the current one: the commands of rmia remote act on it when --host is not
given. rmia remote cluster init already does it for the server it installs. A server rmia knows
keeps its user and key; for another one, give --user, and --ssh-key when the key is not the one
of rmia remote init or of the SSH agent. Nothing is tried on the server.

Needs:    --user for a server rmia does not know yet (rmia remote list shows those it knows).
Writes:   the server, as the current one, in ~/.rmia/config.json.
Prints:   the server now current.`,
		Example: `  rmia remote use 203.0.113.10
  rmia remote use 198.51.100.20 --user admin --ssh-key ~/.ssh/lyon.pem`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ssh.host = args[0]
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			known, ok := c.RemoteServerOf(ssh.host)
			if ok {
				ssh.fill(known)
			}
			if ssh.user == "" {
				return fmt.Errorf("rmia does not know %s yet: give --user", ssh.host)
			}
			if err := ssh.record(cmd, d, known.Role, true); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Current server: %s@%s\n", ssh.user, ssh.host)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&ssh.user, "user", "", "SSH user (default the one recorded for the server)")
	fl.StringVar(&ssh.key, "ssh-key", "", "private SSH key (default the one recorded for the server, the key of rmia remote init, else the keys of the SSH agent)")
	fl.StringVar(&ssh.knownHosts, "known-hosts", "", "known_hosts file (default ~/.ssh/known_hosts)")
	return cmd
}

func newRemoteListCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the servers the commands of rmia remote reached from this machine",
		Long: `Lists the servers recorded on this machine by the commands of rmia remote, with the user and
the key they are reached with and what rmia installed on them. The current server is marked *.

Needs:    nothing.
Writes:   nothing.
Prints:   one line per server: current, host, user, key, role.`,
		Example: `  rmia remote list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			if len(c.RemoteServers) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No server yet. Install one with: rmia remote cluster init --host <host> --user <user>")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "\tHOST\tUSER\tKEY\tROLE")
			for _, r := range c.RemoteServers {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", currentMark(c, r), r.Host, r.User, orDash(r.SSHKey), orDash(r.Role))
			}
			return w.Flush()
		},
	}
}

func currentMark(c config.Context, r config.RemoteServer) string {
	if r.Host == c.RemoteServer {
		return "*"
	}
	return ""
}
