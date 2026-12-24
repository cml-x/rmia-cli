package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

type linkSummary struct {
	Name              string   `json:"name"`
	Application       string   `json:"application"`
	SharedApplication bool     `json:"sharedApplication,omitempty"`
	Engine            string   `json:"engine"`
	TunnelAddress     string   `json:"tunnelAddress,omitempty"`
	RemoteNetworks    []string `json:"remoteNetworks,omitempty"`
	Endpoint          string   `json:"endpoint,omitempty"`
}

type linkStatus struct {
	linkSummary
	State                string   `json:"state"`
	Label                string   `json:"label"`
	Tone                 string   `json:"tone"`
	Phase                string   `json:"phase,omitempty"`
	DeploymentStarted    string   `json:"deploymentStarted,omitempty"`
	Error                string   `json:"error,omitempty"`
	AwaitingFromRemote   []string `json:"awaitingFromRemote"`
	EnvironmentPublicKey string   `json:"environmentPublicKey,omitempty"`
	FileAvailable        bool     `json:"fileAvailable"`
}

// toneSignal is the color of a tone of the console's link page.
func toneSignal(tone string) string {
	switch tone {
	case "success":
		return "green"
	case "warning":
		return "orange"
	case "failed":
		return "red"
	}
	return "gray"
}

// linkSettled tells whether a link no longer moves: the console stops reading it quickly once
// it is connected, waiting for the remote side, failed or not applied.
func linkSettled(state string) bool { return state != "deploying" && state != "starting" }

func readLink(ctx context.Context, t target, name string) (linkStatus, error) {
	var status linkStatus
	err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/links/%s/status", t.env, name), nil, &status)
	return status, err
}

func printLink(cmd *cobra.Command, link linkStatus) {
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "Link %s   %s\n", link.Name, mark(w, toneSignal(link.Tone), link.Label))
	fmt.Fprintf(w, "  application      %s\n", link.Application)
	fmt.Fprintf(w, "  engine           %s\n", link.Engine)
	fmt.Fprintf(w, "  tunnel address   %s\n", orDash(link.TunnelAddress))
	fmt.Fprintf(w, "  remote networks  %s\n", orDash(strings.Join(link.RemoteNetworks, ", ")))
	fmt.Fprintf(w, "  remote entry     %s\n", orDash(link.Endpoint))
	if link.EnvironmentPublicKey != "" {
		fmt.Fprintf(w, "  environment key  %s\n", link.EnvironmentPublicKey)
	}
	if link.Error != "" {
		fmt.Fprintf(w, "  error            %s\n", link.Error)
	}
	if len(link.AwaitingFromRemote) > 0 {
		fmt.Fprintf(w, "  still to give    %s (rmia link set)\n", strings.Join(link.AwaitingFromRemote, ", "))
	}
	if link.FileAvailable {
		fmt.Fprintf(w, "  The file of the remote side is ready: rmia link file %s\n", link.Name)
	}
}

func newLinkCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "link",
		Short: "Create, apply, follow and delete the private links of an environment",
		Long: `A private link joins an environment to a remote network, over WireGuard or IPsec, so that
integrations reach applications of that network and the other way round. The environment opens
the tunnel. These commands do what the Private links page of the console does; the remote side
is installed with rmia remote private-link create, from the file of rmia link file.

The order: create, apply, get the file, install the remote side, give back what the remote
side answered (link set), apply again, follow the status until Connected.`,
		Example: `  rmia link create erp --tunnel-address 10.250.0.2 --remote-network 10.20.0.0/16
  rmia link apply erp --wait 5m
  rmia link file erp --out prod-erp-wireguard.conf
  rmia link set erp --endpoint 198.51.100.7:51820 --peer-public-key <key>
  rmia link status erp`,
	}
	cmd.AddCommand(
		newLinkListCommand(d), newLinkCreateCommand(d), newLinkSetCommand(d), newLinkApplyCommand(d),
		newLinkStatusCommand(d), newLinkFileCommand(d), newLinkRecycleCommand(d), newLinkDeleteCommand(d),
	)
	return cmd
}

func newLinkListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the private links of the environment",
		Long: `Lists the private links of the environment with their engine, tunnel address and remote
networks. The state of each is given by rmia link status, or by rmia env status for all.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   one line per link; with -o json, what the platform answered.`,
		Example: `  rmia link list
  rmia link list -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Links []linkSummary `json:"links"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/cloud/v1/environments/%s/links", t.env), nil, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer.Links, func() {
				if len(answer.Links) == 0 {
					fmt.Fprintln(w, "No private link. Create one with: rmia link create <name> --tunnel-address <address> --remote-network <network>")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tENGINE\tTUNNEL ADDRESS\tREMOTE NETWORKS\tAPPLICATION")
				for _, link := range answer.Links {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", link.Name, link.Engine, orDash(link.TunnelAddress), orDash(strings.Join(link.RemoteNetworks, ", ")), link.Application)
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newLinkCreateCommand(d Deps) *cobra.Command {
	var s scope
	var settings settingsFlags
	var engine, tunnelAddress string
	var remoteNetworks []string
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a private link in the environment",
		Long: `Creates a private link in an application of its own, <environment>-link-<name>, under the rules
of the console's form: a name of at most 30 lowercase letters, digits and dashes, not used in
the environment; the address of the environment in the tunnel, used by no other link of it; at
least one network of the remote side. For IPsec, the identity of the environment is
<name>@<environment> unless given. Nothing is deployed until the link is applied.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   the link in the platform.
Prints:   the application of the link.
Again:    refused: the name is taken.
Next:     rmia link apply <name> --wait 5m, then rmia link file <name>.`,
		Example: `  rmia link create erp --tunnel-address 10.250.0.2 --remote-network 10.20.0.0/16
  rmia link create billing --engine ipsec --tunnel-address 10.250.1.2 --remote-network 10.30.0.0/16 --set ipsec.remoteId=billing.example.com`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			props, err := settings.read()
			if err != nil {
				return err
			}
			if engine != "wireguard" && engine != "ipsec" {
				return errors.New("--engine is wireguard or ipsec")
			}
			props["engine"] = engine
			props["tunnelAddress"] = tunnelAddress
			props["remoteNetworks"] = remoteNetworks
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var answer struct {
				Application string `json:"application"`
			}
			body := map[string]any{"name": args[0], "settings": props}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/links", t.env), body, &answer); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Link %s created (application %s). Deploy it with: rmia link apply %s --wait 5m\n", args[0], answer.Application, args[0])
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&engine, "engine", "wireguard", "wireguard or ipsec")
	fl.StringVar(&tunnelAddress, "tunnel-address", "", "address of the environment in the tunnel, such as 10.250.0.2")
	fl.StringArrayVar(&remoteNetworks, "remote-network", nil, "network of the remote side the environment reaches, such as 10.20.0.0/16; repeat it for several")
	requireFlags(cmd, "tunnel-address", "remote-network")
	settings.bind(cmd, "other settings of the link")
	s.bindEnv(cmd)
	return cmd
}

func newLinkSetCommand(d Deps) *cobra.Command {
	var s scope
	var settings settingsFlags
	var endpoint, peerKey string
	cmd := &cobra.Command{
		Use:   "set <name>",
		Short: "Give a link what the remote side answered, or change its settings",
		Long: `Merges settings into those of a link, as its form in the console: above all what the remote
side gives back once installed, its entry point and, for WireGuard, its public key (printed
by rmia remote private-link create). The change takes effect once the link is applied.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   the settings of the link in the platform.
Prints:   what the remote side still has to give, if anything.
Again:    safe.
Next:     rmia link apply <name> --wait 5m.`,
		Example: `  rmia link set erp --endpoint 198.51.100.7:51820 --peer-public-key <key>
  rmia link set billing --endpoint vpn.example.com --set ipsec.sharedKey=<key>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			props, err := settings.read()
			if err != nil {
				return err
			}
			if endpoint != "" {
				props["endpoint"] = endpoint
			}
			if peerKey != "" {
				wireguard, _ := props["wireguard"].(map[string]any)
				if wireguard == nil {
					wireguard = map[string]any{}
				}
				wireguard["peerPublicKey"] = peerKey
				props["wireguard"] = wireguard
			}
			if len(props) == 0 {
				return errors.New("nothing to change: give --endpoint, --peer-public-key, --set or --file")
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodPatch, t.path("/cloud/v1/environments/%s/links/%s", t.env, args[0]), map[string]any{"settings": props}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Link %s changed. Apply it with: rmia link apply %s --wait 5m\n", args[0], args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "public address or name, and port, the environment opens the tunnel to")
	cmd.Flags().StringVar(&peerKey, "peer-public-key", "", "WireGuard: public key of the remote side")
	settings.bind(cmd, "settings to merge")
	s.bindEnv(cmd)
	return cmd
}

func newLinkApplyCommand(d Deps) *cobra.Command {
	var s scope
	wait := waitFlag{most: d.MaxWait}
	cmd := &cobra.Command{
		Use:   "apply <name>",
		Short: "Deploy a private link with the workflow of the environment",
		Long: `Deploys the link with the workflow of the environment, triggered as from the console. With
--wait, follows it every 10 seconds until it is connected, waits for the remote side, fails,
or the time runs out, then prints its state.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   starts a deployment.
Prints:   that it started; with --wait, the state it reached.
Again:    safe; deploys again what is written.`,
		Example: `  rmia link apply erp
  rmia link apply erp --wait 5m`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			var former linkStatus
			if wait.timeout > 0 {
				if former, err = readLink(cmd.Context(), t, args[0]); err != nil {
					return err
				}
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/links/%s/apply", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deployment of the link %s started\n", args[0])
			var last linkStatus
			if err := wait.until(cmd.Context(), func(ctx context.Context) (bool, error) {
				link, err := readLink(ctx, t, args[0])
				last = link
				return err == nil && newDeployment(former.DeploymentStarted, link.DeploymentStarted) && linkSettled(link.State), err
			}); err != nil {
				return err
			}
			if wait.timeout > 0 {
				printLink(cmd, last)
			}
			return nil
		},
	}
	wait.bind(cmd)
	s.bindEnv(cmd)
	return cmd
}

func newLinkStatusCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "status <name>",
		Short: "Show where a private link stands, as its page in the console",
		Long: `Shows the state of a link with the labels and colors of the console: gray Not applied yet,
Deployment in progress or Starting; orange Waiting for the remote side; green Connected; red
Deployment failed, with the error. Also what the remote side still has to give, and whether
its file is ready.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   the state and the settings of the link; with -o json, what the platform answered.`,
		Example: `  rmia link status erp
  rmia link status erp -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			link, err := readLink(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			return out.print(cmd.OutOrStdout(), link, func() { printLink(cmd, link) })
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newLinkFileCommand(d Deps) *cobra.Command {
	var s scope
	var file string
	cmd := &cobra.Command{
		Use:   "file <name>",
		Short: "Get the file of the remote side of a private link",
		Long: `Gets the file the remote side loads, the same as Download the file in the console: wg-quick for
WireGuard, swanctl for IPsec. It holds no secret. A WireGuard link gives it once the link has
been applied and the environment has made its key; before, the platform says so.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   the file in --out, or nothing without it.
Prints:   the file, or where it was written.
Again:    safe.
Next:     rmia remote private-link create --file <file> --host <host> --user <user>.`,
		Example: `  rmia link file erp
  rmia link file erp --out prod-erp-wireguard.conf`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			content, filename, err := t.api.Text(cmd.Context(), t.path("/cloud/v1/environments/%s/links/%s/remote-file", t.env, args[0]), t.businessUnit)
			if err != nil {
				return err
			}
			if file == "" {
				fmt.Fprint(cmd.OutOrStdout(), content)
				return nil
			}
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "File %s written in %s. Install it with: rmia remote private-link create --file %s --host <host> --user <user>\n", filename, file, file)
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "out", "", "where to write the file (default: print it)")
	s.bindEnv(cmd)
	return cmd
}

func newLinkRecycleCommand(d Deps) *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "recycle <name>",
		Short: "Take a private link down, keeping its settings",
		Long: `Takes down what the link deployed and keeps it: applying it again brings it back. Refused for
a link still deployed together with other links: move it to its own deployment from the
console first.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   undeploys the link.
Prints:   that it is being taken down.
Again:    safe.`,
		Example: `  rmia link recycle erp`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodPost, t.path("/cloud/v1/environments/%s/links/%s/recycle", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "The link %s is being taken down; follow it with: rmia link status %s\n", args[0], args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	return cmd
}

func newLinkDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a private link",
		Long: `Deletes a link as the console does: taken down, then removed with its application. A link
still deployed with other links is taken out of their application, and the rest is deployed
again. The remote side stays installed on its host.
--yes stands for the confirmation.

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   removes the link and what it deployed.
Prints:   that the link is deleted.
Again:    a link already deleted is not found.`,
		Example: `  rmia link delete erp --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return notConfirmed("the private link " + args[0])
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/cloud/v1/environments/%s/links/%s", t.env, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Link %s deleted\n", args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	requireFlags(cmd, "yes")
	return cmd
}
