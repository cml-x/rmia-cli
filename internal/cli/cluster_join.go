package cli

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/clusteragent"
	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/remote"
)

// The token the cluster gives the platform is short: the platform takes a longer one by itself
// once it reaches the cluster. A join that lasts gets a new one.
const (
	accountTokenSeconds = 600
	accountTokenRenew   = 5 * time.Minute
)

// joinPollEvery is how often the platform is asked where the join is.
var joinPollEvery = 5 * time.Second

type joinClusterFlags struct {
	owner                ownerFlags
	ssh                  sshFlags
	name, kubeconfigFile string
	alias, description   string
	timeout              time.Duration
	cancel               bool
}

type joinAnswer struct {
	Name                string `json:"name"`
	RegistrationAddress string `json:"registrationAddress"`
	CAData              string `json:"caData"`
	Token               string `json:"token"`
	ExpireTime          string `json:"expireTime"`
	AgentVersion        string `json:"agentVersion"`
	AccountNamespace    string `json:"accountNamespace"`
	AccountName         string `json:"accountName"`
}

type joinState struct {
	platform.Cluster
	State   string `json:"state"`
	Message string `json:"message"`
}

func newClusterJoinCommand(d Deps) *cobra.Command {
	var f joinClusterFlags
	cmd := &cobra.Command{
		Use:   "join",
		Short: "Make a cluster join the platform by itself, through a tunnel it opens",
		Long: `Joins a cluster the platform cannot reach, or whose kubeconfig must stay on site: the cluster
registers with the platform and opens a tunnel to it, over an outgoing connection only. The
platform then acts on the cluster through that tunnel. No port of the cluster is opened to the
platform and its kubeconfig is sent nowhere. For a cluster the platform reaches at a public
address, rmia cluster create does the same with its kubeconfig.

The command acts on the cluster in one of two ways. Without --kubeconfig, over SSH on a k3s
server: the current server of rmia remote use, or the one of --host. With --kubeconfig, on the
API server of any Kubernetes, with a kubeconfig read on this machine.

It opens the join in the platform, which gives a token that registers this name only, for one
hour. It installs on the cluster the agent that registers and opens the tunnel, and an account
for the platform, with the rights of an administrator of the cluster. It then follows the join
until the cluster is joined: registering, connecting, ready. The platform accepts only the
cluster that registered with the token of this join.

Run again, the command takes up a join that did not end. --cancel gives it up: the platform
forgets the cluster; what was installed on the cluster stays.

Needs:    rmia login; a business unit (rmia set-bu, --business-unit) or --org; SSH access to a
          server of the cluster, or its kubeconfig; from the cluster, an outgoing connection to
          the platform.
Writes:   on the cluster, the agent (namespaces open-cluster-management and
          open-cluster-management-agent) and the account of the platform; in the platform, the
          cluster, then what environments need on it.
Prints:   each step, then the cluster, its labels and the state of its base.
Next:     rmia cluster status <name>, until the base is ready.`,
		Example: `  rmia cluster join --name paris-1 --alias "Paris 1"
  rmia cluster join --name paris-1 --host 203.0.113.10
  rmia cluster join --name lyon-1 --kubeconfig ~/.kube/lyon.yaml --org 298765432109876543
  rmia cluster join --name paris-1 --cancel`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			org, businessUnit, err := f.owner.resolve(d.Context)
			if err != nil {
				return err
			}
			api, err := d.API()
			if err != nil {
				return err
			}
			if f.cancel {
				path := "/cloud/v1/clusters/join/" + url.PathEscape(f.name)
				if org != "" {
					path += "?org=" + url.QueryEscape(org)
				}
				if err := api.Call(cmd.Context(), http.MethodDelete, path, businessUnit, nil, nil); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "The join of %s is given up\n", f.name)
				return nil
			}
			installer, closeInstaller, err := f.installer(cmd, d)
			if err != nil {
				return err
			}
			defer closeInstaller()
			return f.join(cmd, api, installer, org, businessUnit)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.name, "name", "", "name of the cluster in the platform")
	fl.StringVar(&f.kubeconfigFile, "kubeconfig", "", "kubeconfig of the cluster, read on this machine and sent nowhere (default: act over SSH on a k3s server)")
	fl.StringVar(&f.alias, "alias", "", "name shown in the console")
	fl.StringVar(&f.description, "description", "", "what the cluster is for")
	fl.DurationVar(&f.timeout, "timeout", 10*time.Minute, "how long to follow the join before giving the hand back; the join stays open")
	fl.BoolVar(&f.cancel, "cancel", false, "give up a join that did not end, instead of joining")
	f.ssh.bind(fl, hostDefaultCurrent)
	requireFlags(cmd, "name")
	cmd.MarkFlagsMutuallyExclusive("kubeconfig", "host")
	f.owner.bind(cmd, "the cluster serves")
	return cmd
}

func (f *joinClusterFlags) installer(cmd *cobra.Command, d Deps) (clusteragent.Installer, func(), error) {
	if f.kubeconfigFile != "" {
		raw, err := os.ReadFile(f.kubeconfigFile)
		if err != nil {
			return nil, nil, err
		}
		withKubeconfig := d.ClusterInstaller
		if withKubeconfig == nil {
			withKubeconfig = clusteragent.WithKubeconfig
		}
		installer, err := withKubeconfig(raw)
		return installer, func() {}, err
	}
	target, err := f.ssh.resolve(cmd, d)
	if err != nil {
		return nil, nil, err
	}
	session, err := d.Dialer.Dial(cmd.Context(), target)
	if err != nil {
		return nil, nil, err
	}
	return clusteragent.OverSSH(remote.AsRoot(session, target.User)), func() { session.Close() }, nil
}

func (f *joinClusterFlags) join(cmd *cobra.Command, api PlatformAPI, installer clusteragent.Installer, org, businessUnit string) error {
	ctx, w := cmd.Context(), cmd.OutOrStdout()
	var given joinAnswer
	request := map[string]string{"name": f.name}
	for key, value := range map[string]string{"alias": f.alias, "description": f.description, "org": org} {
		if value != "" {
			request[key] = value
		}
	}
	if err := api.Call(ctx, http.MethodPost, "/cloud/v1/clusters/join", businessUnit, request, &given); err != nil {
		return err
	}
	fmt.Fprintf(w, "Join of %s opened, to end before %s\n", f.name, given.ExpireTime)

	first, second, err := clusteragent.Objects(clusteragent.Join{
		Cluster:             f.name,
		RegistrationAddress: given.RegistrationAddress,
		CAData:              given.CAData,
		Token:               given.Token,
		AccountNamespace:    given.AccountNamespace,
		AccountName:         given.AccountName,
	})
	if err != nil {
		return err
	}
	if err := installer.Install(ctx, first, second); err != nil {
		return fmt.Errorf("the agent could not be installed on the cluster: %w", err)
	}
	fmt.Fprintf(w, "Agent %s installed on the cluster; it registers at %s\n", clusteragent.AgentVersion, given.RegistrationAddress)

	accept := map[string]string{}
	if org != "" {
		accept["org"] = org
	}
	path := "/cloud/v1/clusters/join/" + url.PathEscape(f.name) + "/accept"
	deadline := time.Now().Add(f.timeout)
	var tokenTime time.Time
	last := ""
	for {
		if time.Since(tokenTime) > accountTokenRenew {
			token, err := installer.Token(ctx, given.AccountNamespace, given.AccountName, accountTokenSeconds)
			if err != nil {
				return fmt.Errorf("the cluster gave no token for the account of the platform: %w", err)
			}
			accept["token"], tokenTime = token, time.Now()
		}
		var state joinState
		if err := api.Call(ctx, http.MethodPost, path, businessUnit, accept, &state); err != nil {
			return err
		}
		if state.State == "ready" {
			printCluster(cmd, state.Cluster)
			return nil
		}
		if state.State != last {
			fmt.Fprintf(w, "  %s: %s\n", state.State, state.Message)
			last = state.State
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s has not joined after %s (%s). The join stays open: run the same command again to follow it, or add --cancel to give it up", f.name, f.timeout, state.State)
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), fmt.Errorf("the join of %s stays open: run the same command again to follow it", f.name))
		case <-time.After(joinPollEvery):
		}
	}
}
