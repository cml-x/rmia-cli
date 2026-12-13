package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/auth"
	"github.com/cml-x/rmia-cli/internal/config"
)

func newLoginCommand(d Deps) *cobra.Command {
	var issuer, apiURL, clientID string
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to RMIA Platform from a browser",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			profile := config.Profile{
				Issuer:   config.FirstOf(issuer, d.Getenv("RMIA_ISSUER"), config.DefaultIssuer),
				APIURL:   config.FirstOf(apiURL, d.Getenv("RMIA_API_URL"), config.DefaultAPIURL),
				ClientID: config.FirstOf(clientID, d.Getenv("RMIA_CLIENT_ID"), config.DefaultClientID),
			}
			creds, err := d.Auth.Login(cmd.Context(), profile)
			if err != nil {
				return err
			}
			if err := d.Credentials.Save(creds); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Signed in as %s on %s\n", userOf(creds), creds.Profile.APIURL)
			return nil
		},
	}
	cmd.Flags().StringVar(&issuer, "issuer", "", "sign-in address of the platform (RMIA_ISSUER)")
	cmd.Flags().StringVar(&apiURL, "api-url", "", "API address of the platform (RMIA_API_URL)")
	cmd.Flags().StringVar(&clientID, "client-id", "", "client id of the CLI in the sign-in service (RMIA_CLIENT_ID)")
	return cmd
}

func newLogoutCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget the session on this machine",
		Args:  cobra.NoArgs,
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
		Use:   "whoami",
		Short: "Print the signed-in user and organization",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			creds, err := d.Credentials.Load()
			if err != nil {
				return err
			}
			claims, _ := auth.Claims(creds.IDToken)
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "User          %s\n", userOf(creds))
			fmt.Fprintf(out, "Organization  %s (%s)\n",
				claim(claims, "urn:zitadel:iam:user:resourceowner:name"), claim(claims, "urn:zitadel:iam:user:resourceowner:id"))
			fmt.Fprintf(out, "Platform      %s\n", creds.Profile.APIURL)
			return nil
		},
	}
}

func userOf(creds auth.Credentials) string {
	claims, _ := auth.Claims(creds.IDToken)
	return config.FirstOf(claim(claims, "email"), claim(claims, "preferred_username"), claim(claims, "sub"), "unknown user")
}

func claim(claims map[string]any, name string) string {
	value, _ := claims[name].(string)
	return value
}
