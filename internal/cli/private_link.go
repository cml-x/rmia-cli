package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/privatelink"
	"github.com/cml-x/rmia-cli/internal/remote"
)

func newRemotePrivateLinkCreateCommand(d Deps) *cobra.Command {
	var ssh sshFlags
	var file, name, pskFile string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Install your side of a private link, from the file the console gives",
		Long: `Installs on a host of your network the remote side of a private link of an environment,
from the file of the link in the console (Download the file): WireGuard or IPsec (strongSwan).

For WireGuard, the private key is made on the host and kept there; the command prints the public
key to enter in the link. For IPsec, give the shared key agreed with the environment in a file
(--psk-file). The environment opens the tunnel: this side waits for it.

Needs:    the file of the link; --host, or the current server of rmia remote use; --user for a
          server rmia does not know yet; SSH access with a key, the host in known_hosts or
          --accept-new-host; for IPsec, --psk-file.
Writes:   the WireGuard interface or the strongSwan connection on the host, and its firewall rule;
          the server in ~/.rmia/remote/servers.json, without making it current.
Prints:   the address and, for WireGuard, the public key to enter in the link; or that the
          environment is connected.
Again:    safe; the key made on the host is kept. Run it again to see the tunnel connected.`,
		Example: `  rmia remote private-link create --file prod-erp-wireguard.conf --host 198.51.100.7 --user ubuntu
  rmia remote private-link create --file prod-billing-ipsec.conf --psk-file psk.txt --host 198.51.100.8 --user ubuntu`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := ssh.resolve(cmd, d)
			if err != nil {
				return err
			}
			content, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			link, err := privatelink.Parse(content)
			if err != nil {
				return err
			}
			opts := privatelink.Options{Name: name, Log: cmd.ErrOrStderr()}
			if pskFile != "" {
				if opts.SharedKey, err = os.ReadFile(pskFile); err != nil {
					return err
				}
			}
			session, err := d.Dialer.Dial(cmd.Context(), target)
			if err != nil {
				return err
			}
			defer session.Close()

			res, err := privatelink.Install(cmd.Context(), remote.AsRoot(session, target.User), link, opts)
			if err != nil {
				return err
			}
			if err := ssh.record(cmd, d, "private link", false); err != nil {
				return err
			}
			printPrivateLink(cmd, target, link, res)
			return nil
		},
	}
	fl := cmd.Flags()
	ssh.bind(fl, hostDefaultCurrent)
	fl.StringVar(&file, "file", "", "file of the link, <environment>-<link>-wireguard.conf or -ipsec.conf")
	fl.StringVar(&name, "name", "", "name of the interface or connection on the host (default the name of the link)")
	fl.StringVar(&pskFile, "psk-file", "", "IPsec: file holding the shared key agreed with the environment")
	requireFlags(cmd, "file")
	return cmd
}

func printPrivateLink(cmd *cobra.Command, t remote.Target, link privatelink.Link, r privatelink.Result) {
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "Your side of the link %s (environment %s) is installed on %s.\n", link.Name, link.Environment, t.Host)
	if r.Connected {
		fmt.Fprintln(w, "The environment is connected.")
		return
	}
	fmt.Fprintln(w, "Enter in the properties of the link, in the console, then apply the changes of the environment:")
	fmt.Fprintf(w, "  public address of this host  %s (UDP %s open to the environment)\n", t.Hostname(), r.Port)
	if r.PublicKey != "" {
		fmt.Fprintf(w, "  public key of this side      %s\n", r.PublicKey)
	}
	fmt.Fprintln(w, "The environment then opens the tunnel; run the command again to see it connected.")
}
