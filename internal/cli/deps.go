// Package cli holds the commands of rmia. They depend on the interfaces below only: main gives
// the real implementations, the tests give fakes.
package cli

import (
	"context"
	"io"
	"time"

	"github.com/cml-x/rmia-cli/internal/auth"
	"github.com/cml-x/rmia-cli/internal/clusteragent"
	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/remote"
)

type Authenticator interface {
	Login(ctx context.Context, profile config.Profile) (auth.Credentials, error)
}

type CredentialStore interface {
	Load() (auth.Credentials, error)
	Save(auth.Credentials) error
	Delete() error
}

// ContextStore keeps ~/.rmia/config.json: region, organization, business unit.
type ContextStore interface {
	Load() (config.Context, error)
	Save(config.Context) error
}

type Dialer interface {
	Dial(ctx context.Context, t remote.Target) (remote.Session, error)
}

type ClusterRegistry interface {
	RegisterCluster(ctx context.Context, r platform.ClusterRequest) (platform.Cluster, error)
}

type AddonSwitch interface {
	SetClusterAddon(ctx context.Context, r platform.AddonRequest) (platform.AddonState, error)
}

// PlatformAPI calls the API of the platform in a business unit, as the console does.
type PlatformAPI interface {
	Call(ctx context.Context, method, path, businessUnit string, in, out any) error
	Text(ctx context.Context, path, businessUnit string) (content, filename string, err error)
	Download(ctx context.Context, path, businessUnit string) (data []byte, filename string, err error)
}

// Prompter asks the person at the terminal: a choice in a list, a line to type.
type Prompter interface {
	Choose(title string, items []string, current int) (int, error)
	Ask(question string) (string, error)
}

type BusinessUnitLister interface {
	BusinessUnits(ctx context.Context) ([]config.Named, error)
}

// Deps are the collaborators of the commands.
type Deps struct {
	Out, Err io.Writer
	Home     string
	Version  string
	// Terminal says the output is a terminal a person reads; Color, that it shows colors.
	Terminal, Color bool
	// Prompt asks the person at the terminal; nil when nobody is there to answer: a pipe, a
	// script, an agent or the MCP server.
	Prompt Prompter
	// MaxWait is the longest --wait follows a deployment; 0: as long as asked.
	MaxWait time.Duration

	// BrowserAuth signs in from the browser, answering on the loopback port given (0: any).
	BrowserAuth func(port int) Authenticator
	DeviceAuth  Authenticator
	Credentials CredentialStore
	Context     ContextStore
	// Settings reads what the platform of a region gives the CLI, before anyone is signed in.
	Settings func(ctx context.Context, platformURL string) (config.Settings, error)
	Dialer   Dialer
	// Built on demand, from the stored credentials.
	Clusters      func() (ClusterRegistry, error)
	Addons        func() (AddonSwitch, error)
	BusinessUnits func() (BusinessUnitLister, error)
	API           func() (PlatformAPI, error)
	// ClusterInstaller acts on a cluster that joins, from its kubeconfig; nil calls its API server.
	ClusterInstaller func(kubeconfig []byte) (clusteragent.Installer, error)
	// Programs runs the tools of the addons; nil runs those of the machine.
	Programs Programs
	// RemoteFile and AddonFile keep the servers of rmia remote and the addons of this machine;
	// nil keeps them in remote/servers.json and addons/addons.json of Home.
	RemoteFile MachineFile[config.Remote]
	AddonFile  MachineFile[config.Addons]
}

// MachineFile is a file of ~/.rmia that belongs to this machine, apart from config.json.
type MachineFile[T any] interface {
	Load() (T, error)
	Update(ctx context.Context, change func(*T)) (T, error)
}

func (d Deps) remoteFile() MachineFile[config.Remote] {
	if d.RemoteFile != nil {
		return d.RemoteFile
	}
	return config.JSONFile[config.Remote]{Path: config.RemoteFilePath(d.Home)}
}

func (d Deps) addonFile() MachineFile[config.Addons] {
	if d.AddonFile != nil {
		return d.AddonFile
	}
	return config.JSONFile[config.Addons]{Path: config.AddonFilePath(d.Home)}
}
