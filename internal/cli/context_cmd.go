package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/config"
)

func newSetBUCommand(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "set-bu <business unit>",
		Short: "Choose the business unit the next commands act in, by its id or its name",
		Long: `Records the business unit in ~/.rmia/config.json. create cluster, enable and disable then act
in it unless --business-unit or --org says otherwise. The business unit must be one of your
organization, as the console lists them.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			if c.Org == nil {
				return errors.New("no organization yet: run rmia login first")
			}
			lister, err := d.BusinessUnits()
			if err != nil {
				return err
			}
			units, err := lister.BusinessUnits(cmd.Context())
			if err != nil {
				return err
			}
			unit, err := pick(units, args[0])
			if err != nil {
				return err
			}
			c.BusinessUnit = &unit
			if err := d.Context.Save(c); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Business unit %s, in %s\n", named(&unit, ""), named(c.Org, ""))
			return nil
		},
	}
}

// pick finds a business unit by its id, or by its name when no id matches.
func pick(units []config.Named, wanted string) (config.Named, error) {
	var byName []config.Named
	for _, u := range units {
		if u.ID == wanted {
			return u, nil
		}
		if strings.EqualFold(u.Name, wanted) {
			byName = append(byName, u)
		}
	}
	switch len(byName) {
	case 1:
		return byName[0], nil
	case 0:
		names := make([]string, len(units))
		for i, u := range units {
			names[i] = named(&u, "")
		}
		return config.Named{}, fmt.Errorf("no business unit %q in your organization; there are: %s", wanted, strings.Join(names, ", "))
	default:
		return config.Named{}, fmt.Errorf("several business units are named %q: give its id", wanted)
	}
}

func newConfigCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Show or write ~/.rmia/config.json",
	}
	var region, clientID string
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Write the region the CLI talks to; the install script runs it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			next, err := config.ForRegion(region, clientID)
			if err != nil {
				return err
			}
			// The organization and the business unit hold as long as the platform is the same.
			if current, err := d.Context.Load(); err == nil && current.PlatformURL == next.PlatformURL {
				next.Org, next.BusinessUnit = current.Org, current.BusinessUnit
			}
			if err := d.Context.Save(next); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Region %s (%s). Sign in with: rmia login\n", config.FirstOf(next.Region, "default"), next.PlatformURL)
			return nil
		},
	}
	initCmd.Flags().StringVar(&region, "region", "", "region of the platform, such as eu (default platform.rmia.io)")
	initCmd.Flags().StringVar(&clientID, "client-id", "", "client id of the CLI in that region, when rmia does not know it")

	show := &cobra.Command{
		Use:   "show",
		Short: "Print ~/.rmia/config.json",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			data, _ := json.MarshalIndent(c, "", "  ")
			fmt.Fprintln(cmd.OutOrStdout(), string(data))
			return nil
		},
	}
	cmd.AddCommand(initCmd, show)
	return cmd
}
