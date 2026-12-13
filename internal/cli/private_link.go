package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/privatelink"
	"github.com/cml-x/rmia-cli/internal/remote"
)

func newInstallPrivateLinkCommand(d Deps) *cobra.Command {
	var ssh sshFlags
	var file, name, pskFile string
	cmd := &cobra.Command{
		Use:   "private-link",
		Short: "Install your side of a private link, from the file the console gives",
		Long: `Installs on a host of your network the remote side of a private link of an environment,
from the file of the link in the console (Download the file): WireGuard or IPsec (strongSwan).

For WireGuard, the private key is made on the host and kept there; the command prints the public
key to enter in the link. For IPsec, give the shared key agreed with the environment in a file
(--psk-file). The environment opens the tunnel: this side waits for it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := ssh.target()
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
			printPrivateLink(cmd, target, link, res)
			return nil
		},
	}
	fl := cmd.Flags()
	ssh.bind(fl)
	fl.StringVar(&file, "file", "", "file of the link, <environment>-<link>-wireguard.conf or -ipsec.conf")
	fl.StringVar(&name, "name", "", "name of the interface or connection on the host (default the name of the link)")
	fl.StringVar(&pskFile, "psk-file", "", "IPsec: file holding the shared key agreed with the environment")
	_ = cmd.MarkFlagRequired("file")
	_ = cmd.MarkFlagRequired("host")
	_ = cmd.MarkFlagRequired("user")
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
