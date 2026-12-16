package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"
)

func newRemoteCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Work on your servers over SSH: key, current server, k3s cluster, servers, kubectl, private links",
		Long: `Every command that reaches one of your servers over SSH is under rmia remote. They connect
with a key only, never a password: --ssh-key, otherwise the key recorded for the server or the key
of rmia remote init, otherwise the keys of the SSH agent.

They act on the server of --host or, without it, on the current server: the last one installed
with rmia remote cluster init, or the one chosen with rmia remote use. Each prints first the server
it acts on. rmia remote list shows the servers recorded on this machine, with their user and key,
so that --user and --ssh-key are needed once per server only.`,
		Example: `  rmia remote init
  rmia remote cluster init --host 203.0.113.10 --user ubuntu
  rmia remote server add --host 203.0.113.11
  rmia remote kubectl get node
  rmia remote use 198.51.100.20
  rmia remote private-link create --file prod-erp-wireguard.conf --host 198.51.100.7 --user ubuntu`,
	}
	cluster := &cobra.Command{
		Use:     "cluster",
		Short:   "Install a k3s cluster on your servers",
		Long:    "Installs a k3s cluster on a server of yours, over SSH. See rmia remote cluster init.",
		Example: "  rmia remote cluster init --host 203.0.113.10 --user ubuntu",
	}
	cluster.AddCommand(newRemoteClusterInitCommand(d))
	server := &cobra.Command{
		Use:     "server",
		Short:   "Add servers to a k3s cluster",
		Long:    "Adds servers of yours to a cluster installed with rmia remote cluster init. See rmia remote server add.",
		Example: "  rmia remote server add --host 203.0.113.11",
	}
	server.AddCommand(newRemoteServerAddCommand(d))
	link := &cobra.Command{
		Use:     "private-link",
		Short:   "Install your side of a private link on a server",
		Long:    "Installs on a server of your network your side of a private link. See rmia remote private-link create.",
		Example: "  rmia remote private-link create --file prod-erp-wireguard.conf --host 198.51.100.7 --user ubuntu",
	}
	link.AddCommand(newRemotePrivateLinkCreateCommand(d))
	cmd.AddCommand(newRemoteInitCommand(d), newRemoteUseCommand(d), newRemoteListCommand(d), cluster, server, newRemoteKubectlCommand(d), link)
	return cmd
}

// remoteKey is where rmia remote init keeps the private key; the public key is beside it, .pub.
func remoteKey(home string) string { return filepath.Join(home, "ssh", "id_ed25519") }

func newRemoteInitCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Make the SSH key of rmia, if there is none yet, and print its public key",
		Long: `Makes an Ed25519 key pair for the commands of rmia remote, when there is none yet, and prints
its public key. Add that line to ~/.ssh/authorized_keys of the user rmia connects as, on each
server. The private key stays on this machine, readable by you only, and is never printed.

The commands of rmia remote use this key when --ssh-key is not given.

Needs:    nothing.
Writes:   ~/.rmia/ssh/id_ed25519 and id_ed25519.pub, when they do not exist yet.
Prints:   the path of the key and its public key.
Again:    safe; the key in place is kept and its public key printed again.
Next:     add the public key to the servers, then rmia remote cluster init.`,
		Example: `  rmia remote init`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := remoteKey(d.Home)
			public, made, err := ensureRemoteKey(path)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if made {
				fmt.Fprintf(w, "SSH key made: %s\n", path)
			} else {
				fmt.Fprintf(w, "SSH key in place: %s\n", path)
			}
			fmt.Fprintf(w, "Add this line to ~/.ssh/authorized_keys on each server:\n%s", public)
			return nil
		},
	}
}

// ensureRemoteKey makes the key pair at path when there is none, and gives its public key.
func ensureRemoteKey(path string) (public []byte, made bool, err error) {
	if public, err = os.ReadFile(path + ".pub"); err == nil {
		return public, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	if _, err := os.Stat(path); err == nil {
		return nil, false, fmt.Errorf("%s exists without %s.pub; remove it or give its public key", path, path)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, false, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "rmia")
	if err != nil {
		return nil, false, err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, false, err
	}
	public = ssh.MarshalAuthorizedKey(sshPub)
	public = append(public[:len(public)-1], []byte(" rmia\n")...)
	if err := writePrivate(path, pem.EncodeToMemory(block)); err != nil {
		return nil, false, err
	}
	if err := os.WriteFile(path+".pub", public, 0o644); err != nil {
		return nil, false, err
	}
	return public, true, nil
}
