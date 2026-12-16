package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/remote"
)

// sshFlags are the flags of every command that reaches a host.
type sshFlags struct {
	host, user, key, knownHosts string
	acceptNewHost               bool
}

const hostDefaultCurrent = "address of the server, host or host:port (default the current server of rmia remote use)"

func (f *sshFlags) bind(flags *pflag.FlagSet, hostUsage string) {
	flags.StringVar(&f.host, "host", "", hostUsage)
	flags.StringVar(&f.user, "user", "", "SSH user (default the one recorded for the server); another user than root needs sudo without password")
	flags.StringVar(&f.key, "ssh-key", "", "private SSH key (default the one recorded for the server, the key of rmia remote init, else the keys of the SSH agent)")
	flags.StringVar(&f.knownHosts, "known-hosts", "", "known_hosts file (default ~/.ssh/known_hosts)")
	flags.BoolVar(&f.acceptNewHost, "accept-new-host", false, "add the key of a host not yet in known_hosts")
}

func (f *sshFlags) target(home string) (remote.Target, error) {
	if f.host == "" || f.user == "" {
		return remote.Target{}, errors.New("--host and --user are required to reach the host")
	}
	key := f.key
	if key == "" {
		if _, err := os.Stat(remoteKey(home)); err == nil {
			key = remoteKey(home)
		}
	}
	return remote.Target{Host: f.host, User: f.user, KeyPath: key, KnownHosts: f.knownHosts, AcceptNewHost: f.acceptNewHost}, nil
}

// resolve completes the flags from the servers recorded on this machine: the current server
// when --host is not given, then the user and key recorded for the host. It prints the server
// the command acts on.
func (f *sshFlags) resolve(cmd *cobra.Command, d Deps) (remote.Target, error) {
	r, err := d.remoteFile().Load()
	if err != nil {
		return remote.Target{}, err
	}
	if f.host == "" {
		if r.Current == "" {
			return remote.Target{}, noCurrentServer(r)
		}
		f.host = r.Current
	}
	if known, ok := r.Of(f.host); ok {
		f.fill(known)
	}
	if f.user == "" {
		return remote.Target{}, fmt.Errorf("rmia does not know %s yet: give --user", f.host)
	}
	target, err := f.target(d.Home)
	if err != nil {
		return remote.Target{}, err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "On %s@%s\n", target.User, target.Host)
	return target, nil
}

func (f *sshFlags) fill(known config.RemoteServer) {
	if f.user == "" {
		f.user = known.User
	}
	if f.key == "" {
		f.key = known.SSHKey
	}
	if f.knownHosts == "" {
		f.knownHosts = known.KnownHosts
	}
}

// record keeps how the server was reached, for the next commands; current makes it the server
// they reach without --host.
func (f *sshFlags) record(cmd *cobra.Command, d Deps, role string, current bool) error {
	_, err := d.remoteFile().Update(cmd.Context(), func(r *config.Remote) {
		r.Record(config.RemoteServer{Host: f.host, User: f.user, SSHKey: f.key, KnownHosts: f.knownHosts, Role: role})
		if current {
			r.Current = f.host
		}
	})
	return err
}

func noCurrentServer(r config.Remote) error {
	if len(r.Servers) == 0 {
		return errors.New("no server yet: give --host and --user, or install one with rmia remote cluster init --host <host> --user <user>")
	}
	hosts := make([]string, len(r.Servers))
	for i, s := range r.Servers {
		hosts[i] = s.Host
	}
	return fmt.Errorf("no current server: give --host, or choose one with rmia remote use <host> (%s)", strings.Join(hosts, ", "))
}
