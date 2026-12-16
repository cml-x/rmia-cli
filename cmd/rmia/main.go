// Command rmia is the composition root: it builds the real collaborators and hands them to the
// commands.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/term"

	"github.com/cml-x/rmia-cli/internal/auth"
	"github.com/cml-x/rmia-cli/internal/cli"
	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/prompt"
	"github.com/cml-x/rmia-cli/internal/remote"
)

// Set by the release build.
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		var code cli.ExitCode
		if errors.As(err, &code) {
			os.Exit(int(code))
		}
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	home, err := config.Home()
	if err != nil {
		return err
	}
	if err := config.MoveMachineFiles(ctx, home); err != nil {
		return err
	}
	// Every client of the process, the catalog's included, names rmia and carries the trace.
	http.DefaultTransport = platform.Tagged(http.DefaultTransport, version)
	httpClient := &http.Client{Timeout: 60 * time.Second}
	store := auth.FileStore{Path: filepath.Join(home, "credentials.json")}
	tokens := auth.StoredTokens{Store: store, HTTP: httpClient}
	// A client of the platform the user signed in to, on its API or on its sign-in service.
	client := func(baseURL func(auth.Credentials) string) (*platform.Client, error) {
		creds, err := store.Load()
		if err != nil {
			return nil, err
		}
		return &platform.Client{BaseURL: baseURL(creds), HTTP: httpClient, Tokens: tokens}, nil
	}
	api := func(c auth.Credentials) string { return c.Profile.APIURL }
	issuer := func(c auth.Credentials) string { return c.Profile.Issuer }

	terminal := term.IsTerminal(int(os.Stdout.Fd()))
	deps := cli.Deps{
		Out:      os.Stdout,
		Err:      os.Stderr,
		Home:     home,
		Version:  version,
		Terminal: terminal,
		Prompt:   askerOf(terminal),
		Color:    terminal && os.Getenv("NO_COLOR") == "" && showsColors(os.Stdout),
		BrowserAuth: func(port int) cli.Authenticator {
			return auth.BrowserLogin{HTTP: httpClient, Out: os.Stderr, Open: openBrowser, Port: port}
		},
		DeviceAuth:  auth.DeviceLogin{HTTP: httpClient, Out: os.Stderr},
		Credentials: store,
		Context:     config.ContextFile{Path: filepath.Join(home, "config.json")},
		Settings: func(ctx context.Context, platformURL string) (config.Settings, error) {
			return platform.Settings(ctx, httpClient, platformURL)
		},
		Dialer:        remote.SSHDialer{Passphrase: askPassphrase},
		Clusters:      func() (cli.ClusterRegistry, error) { return client(api) },
		Addons:        func() (cli.AddonSwitch, error) { return client(api) },
		BusinessUnits: func() (cli.BusinessUnitLister, error) { return client(issuer) },
		API:           func() (cli.PlatformAPI, error) { return client(api) },
	}
	return cli.Execute(ctx, cli.NewRootCommand(deps))
}

// askerOf asks the person at the terminal, when both the input and the output are one.
func askerOf(terminal bool) cli.Prompter {
	if !terminal || !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	return prompt.Terminal{In: os.Stdin, Out: os.Stderr}
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func askPassphrase(keyPath string) ([]byte, error) {
	fmt.Fprintf(os.Stderr, "Passphrase of %s: ", keyPath)
	passphrase, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return passphrase, err
}
