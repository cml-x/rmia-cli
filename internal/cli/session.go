package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/auth"
	"github.com/cml-x/rmia-cli/internal/config"
)

const (
	orgIDClaim   = "urn:zitadel:iam:user:resourceowner:id"
	orgNameClaim = "urn:zitadel:iam:user:resourceowner:name"
)

// OrganizationOf is the organization of a user, from the claims of the sign-in service, or nil
// when they do not carry it.
func OrganizationOf(claims map[string]any) *config.Named {
	org := claim(claims, orgIDClaim)
	if org == "" {
		return nil
	}
	return &config.Named{ID: org, Name: claim(claims, orgNameClaim)}
}

func newLoginCommand(d Deps) *cobra.Command {
	var issuer, apiURL string
	var noBrowser bool
	var port int
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to RMIA Platform from your browser",
		Long: `Opens the sign-in page of the platform in your browser, as the console does (authorization
code with PKCE). Once you are signed in, rmia keeps your session in ~/.rmia/credentials.json and
your organization in ~/.rmia/config.json, then prints who you are.

The region comes from ~/.rmia/config.json, written by the install script (--region). On a host
without a browser, --no-browser shows a code to confirm from another device.

Needs:    rmia config init (the install script runs it).
Writes:   ~/.rmia/credentials.json (the session), the organization in ~/.rmia/config.json.
Prints:   the user, the region, the organization and the business unit, as rmia whoami.
Again:    safe; signing in to another organization drops the business unit.
Next:     rmia set-bu <business unit>.`,
		Example: `  rmia login
  rmia login --no-browser`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			// A file written before the platform gave the settings, or none at all.
			if !c.Complete() {
				settings, err := d.Settings(cmd.Context(), c.PlatformURL)
				if err != nil {
					return err
				}
				c = c.With(settings)
			}
			c.Issuer = config.FirstOf(issuer, c.Issuer)
			c.APIURL = config.FirstOf(apiURL, c.APIURL)

			var a Authenticator = d.DeviceAuth
			if !noBrowser {
				a = d.BrowserAuth(port)
			}
			creds, err := a.Login(cmd.Context(), c.Profile())
			if err != nil {
				return err
			}
			if err := d.Credentials.Save(creds); err != nil {
				return err
			}
			claims, _ := auth.Claims(creds.IDToken)
			if org := claim(claims, orgIDClaim); org != "" {
				// A business unit belongs to one organization: another organization drops it.
				if c.Org != nil && c.Org.ID != org {
					c.BusinessUnit, c.Environment = nil, nil
				}
				c.Org = &config.Named{ID: org, Name: claim(claims, orgNameClaim)}
			}
			if err := d.Context.Save(c); err != nil {
				return err
			}
			printWhoami(cmd.OutOrStdout(), creds, c)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&noBrowser, "no-browser", false, "sign in with a code confirmed from another device")
	fl.IntVar(&port, "callback-port", config.CallbackPort, "local port the browser comes back to, as registered in the sign-in service")
	fl.StringVar(&issuer, "issuer", "", "sign-in service, instead of the one of config.json")
	fl.StringVar(&apiURL, "api-url", "", "API of the platform, instead of the one of config.json")
	return cmd
}

func newLogoutCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:     "logout",
		Short:   "Forget the session on this machine",
		Long:    "Deletes ~/.rmia/credentials.json. The context of ~/.rmia/config.json stays. Prints \"Signed out\". Safe to run again.",
		Example: "  rmia logout",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := d.Credentials.Delete(); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Signed out")
			return nil
		},
	}
}

func newWhoamiCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:     "whoami",
		Short:   "Print the signed-in user, the region, the organization, the business unit and the environment",
		Long:    "Prints who is signed in on this machine, and where the next commands act. Changes nothing. Needs rmia login.",
		Example: "  rmia whoami",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			creds, err := d.Credentials.Load()
			if err != nil {
				return err
			}
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			printWhoami(cmd.OutOrStdout(), creds, c)
			return nil
		},
	}
}

func printWhoami(w io.Writer, creds auth.Credentials, c config.Context) {
	claims := creds.UserClaims()
	user := config.FirstOf(claim(claims, "email"), claim(claims, "preferred_username"), claim(claims, "sub"), "unknown user")
	fmt.Fprintf(w, "User           %s\n", user)
	fmt.Fprintf(w, "Region         %s (%s)\n", config.FirstOf(c.Region, "default"), c.PlatformURL)
	fmt.Fprintf(w, "Organization   %s\n", named(c.Org, "unknown"))
	fmt.Fprintf(w, "Business unit  %s\n", named(c.BusinessUnit, "none, choose one with rmia set-bu <business unit>"))
	fmt.Fprintf(w, "Environment    %s\n", environmentShown(c.Environment))
}

func named(n *config.Named, none string) string {
	if n == nil {
		return none
	}
	if n.Name == "" {
		return n.ID
	}
	return fmt.Sprintf("%s (%s)", n.Name, n.ID)
}

func claim(claims map[string]any, name string) string {
	value, _ := claims[name].(string)
	return value
}
