// Package cli holds the commands of rmia. They depend on the interfaces below only: main gives
// the real implementations, the tests give fakes.
package cli

import (
	"context"
	"io"

	"github.com/cml-x/rmia-cli/internal/auth"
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

type BusinessUnitLister interface {
	BusinessUnits(ctx context.Context) ([]config.Named, error)
}

// Deps are the collaborators of the commands.
type Deps struct {
	Out, Err io.Writer
	Home     string
	Version  string

	// BrowserAuth signs in from the browser, answering on the loopback port given (0: any).
	BrowserAuth func(port int) Authenticator
	DeviceAuth  Authenticator
	Credentials CredentialStore
	Context     ContextStore
	Dialer      Dialer
	// Built on demand, from the stored credentials.
	Clusters      func() (ClusterRegistry, error)
	Addons        func() (AddonSwitch, error)
	BusinessUnits func() (BusinessUnitLister, error)
}
