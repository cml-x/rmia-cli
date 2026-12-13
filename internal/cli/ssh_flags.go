package cli

import (
	"errors"

	"github.com/spf13/pflag"

	"github.com/cml-x/rmia-cli/internal/remote"
)

// sshFlags are the flags of every command that reaches a host.
type sshFlags struct {
	host, user, key, knownHosts string
	acceptNewHost               bool
}

func (f *sshFlags) bind(flags *pflag.FlagSet) {
	flags.StringVar(&f.host, "host", "", "address of the host, host or host:port")
	flags.StringVar(&f.user, "user", "", "SSH user; another user than root needs sudo without password")
	flags.StringVar(&f.key, "ssh-key", "", "private SSH key; without it, the keys of the SSH agent")
	flags.StringVar(&f.knownHosts, "known-hosts", "", "known_hosts file (default ~/.ssh/known_hosts)")
	flags.BoolVar(&f.acceptNewHost, "accept-new-host", false, "add the key of a host not yet in known_hosts")
}

func (f *sshFlags) target() (remote.Target, error) {
	if f.host == "" || f.user == "" {
		return remote.Target{}, errors.New("--host and --user are required to reach the host")
	}
	return remote.Target{Host: f.host, User: f.user, KeyPath: f.key, KnownHosts: f.knownHosts, AcceptNewHost: f.acceptNewHost}, nil
}
