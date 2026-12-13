// Command rmia is the composition root: it builds the real collaborators and hands them to the
// commands.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"golang.org/x/term"

	"github.com/cml-x/rmia-cli/internal/auth"
	"github.com/cml-x/rmia-cli/internal/cli"
	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/remote"
)

// Set by the release build.
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	home, err := config.Home()
	if err != nil {
		return err
	}
	httpClient := &http.Client{Timeout: 60 * time.Second}
	store := auth.FileStore{Path: filepath.Join(home, "credentials.json")}
	// The client of the platform the user signed in to.
	platformClient := func() (*platform.Client, error) {
		creds, err := store.Load()
		if err != nil {
			return nil, err
		}
		return &platform.Client{
			BaseURL: creds.Profile.APIURL,
			HTTP:    httpClient,
			Tokens:  auth.StoredTokens{Store: store, HTTP: httpClient},
		}, nil
	}

	deps := cli.Deps{
		Out:         os.Stdout,
		Err:         os.Stderr,
		Home:        home,
		Version:     version,
		Getenv:      os.Getenv,
		Auth:        auth.DeviceLogin{HTTP: httpClient, Out: os.Stderr},
		Credentials: store,
		Dialer:      remote.SSHDialer{Passphrase: askPassphrase},
		Clusters:    func() (cli.ClusterRegistry, error) { return platformClient() },
		Addons:      func() (cli.AddonSwitch, error) { return platformClient() },
	}
	return cli.NewRootCommand(deps).ExecuteContext(ctx)
}

func askPassphrase(keyPath string) ([]byte, error) {
	fmt.Fprintf(os.Stderr, "Passphrase of %s: ", keyPath)
	passphrase, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return passphrase, err
}
