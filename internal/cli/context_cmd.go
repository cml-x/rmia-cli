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
		Use:     "set-bu [<business unit>]",
		Aliases: []string{"switch-bu"},
		Short:   "Choose the business unit the next commands act in, by its id or its name, or in a list",
		Long: `Records the business unit in ~/.rmia/config.json, with the list of those of your organization.
The commands then act in it unless --business-unit or --org says otherwise. The business unit
must be one of your organization, as the console lists them. Without a name, a list shows them
(name, id) to choose from with the arrows, as the selector of the console does. Choosing
another business unit drops the environment, and asks the platform to prepare the business
unit for you, as the console does.

Needs:    rmia login; a terminal to choose from the list.
Writes:   businessUnit and businessUnits in ~/.rmia/config.json.
Prints:   the business unit and its organization; an unknown name lists those that exist.
Again:    safe; the last one chosen holds.
Next:     rmia set-env, or rmia bu create <name> for a new one.`,
		Example: `  rmia set-bu payments
  rmia set-bu 312456789012345678
  rmia switch-bu`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			if c.Org == nil {
				return errors.New("no organization yet: run rmia login first")
			}
			units, err := listUnits(cmd.Context(), d, &c)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			var unit config.Named
			switch {
			case len(args) == 1:
				if unit, err = pick(units, args[0]); err != nil {
					return err
				}
			case len(units) == 0:
				return errors.New("your organization has no business unit yet: create one with rmia bu create <name>")
			case d.Prompt == nil:
				return fmt.Errorf("give the business unit: rmia set-bu <name or id>\n%s", strings.Join(unitLabels(units), "\n"))
			default:
				i, err := d.Prompt.Choose("Business unit", unitLabels(units), max(indexOfUnit(units, c.BusinessUnit), 0))
				if err != nil {
					return err
				}
				unit = units[i]
			}
			if c.BusinessUnit == nil || c.BusinessUnit.ID != unit.ID {
				useUnit(cmd.Context(), d, w, &c, unit)
			}
			c.BusinessUnit = &unit
			if _, err := updateContext(cmd.Context(), d, func(now *config.Context) {
				now.BusinessUnits, now.BusinessUnit, now.Environment = c.BusinessUnits, c.BusinessUnit, c.Environment
			}); err != nil {
				return err
			}
			fmt.Fprintf(w, "Business unit %s, in %s\n", named(&unit, ""), named(c.Org, ""))
			return nil
		},
	}
}

func newBUCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bu",
		Short: "List and create the business units of your organization",
		Long: `A business unit groups the environments, projects and configurations of a team; the
commands act in the one of rmia set-bu. These commands do what the selector of business units
of the console does.`,
		Example: `  rmia bu list
  rmia bu create payments`,
	}
	cmd.AddCommand(newBUListCommand(d), newBUCreateCommand(d))
	return cmd
}

func newBUListCommand(d Deps) *cobra.Command {
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the business units of your organization",
		Long: `Lists the business units of your organization, as the selector of the console does, and
keeps the list in ~/.rmia/config.json. The one the commands act in is marked with *.

Needs:    rmia login.
Writes:   businessUnits in ~/.rmia/config.json.
Prints:   one line per business unit: name and id.
Again:    safe.
Next:     rmia set-bu <name or id>.`,
		Example: "  rmia bu list",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			units, err := listUnits(cmd.Context(), d, &c)
			if err != nil {
				return err
			}
			// The list kept is a memory of the last reading: a context that cannot be written,
			// as the one of the hosted server, does not stop the answer.
			_, _ = updateContext(cmd.Context(), d, func(now *config.Context) { now.BusinessUnits = units })
			w := cmd.OutOrStdout()
			return out.print(w, units, func() {
				if len(units) == 0 {
					fmt.Fprintln(w, "No business unit. Create one with: rmia bu create <name>")
					return
				}
				for i, label := range unitLabels(units) {
					mark := " "
					if i == indexOfUnit(units, c.BusinessUnit) {
						mark = "*"
					}
					fmt.Fprintf(w, "%s %s\n", mark, label)
				}
			})
		},
	}
	out.bind(cmd)
	return cmd
}

func newBUCreateCommand(d Deps) *cobra.Command {
	var out outputFlag
	var use bool
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a business unit in your organization",
		Long: fmt.Sprintf(`Creates a business unit, as the console does. The name is written in capitals and has at
most %d characters. The business unit becomes the one the commands act in with --use, or when
none was chosen yet.

Needs:    rmia login.
Writes:   the business unit in the platform; with --use, businessUnit in ~/.rmia/config.json.
Prints:   the business unit created: name and id.
Again:    creates another business unit.
Next:     rmia set-bu <name>, then rmia env create.`, businessUnitNameLength),
		Example: `  rmia bu create payments
  rmia bu create billing --use`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := d.Context.Load()
			if err != nil {
				return err
			}
			if c.Org == nil {
				return errors.New("no organization yet: run rmia login first")
			}
			unit, err := createUnit(cmd.Context(), d, c, args[0])
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			chosen := use || c.BusinessUnit == nil
			if chosen {
				useUnit(cmd.Context(), d, w, &c, unit)
			}
			if _, err := updateContext(cmd.Context(), d, func(now *config.Context) {
				now.BusinessUnits = append(now.BusinessUnits, unit)
				if chosen {
					now.BusinessUnit, now.Environment = c.BusinessUnit, c.Environment
				}
			}); err != nil {
				return err
			}
			return out.print(w, unit, func() {
				fmt.Fprintf(w, "Business unit %s created in %s\n", named(&unit, ""), named(c.Org, ""))
				if chosen {
					fmt.Fprintln(w, "The next commands act in it.")
				} else {
					fmt.Fprintf(w, "Act in it with: rmia set-bu %s\n", unit.Name)
				}
			})
		},
	}
	cmd.Flags().BoolVar(&use, "use", false, "make it the business unit of rmia set-bu")
	out.bind(cmd)
	return cmd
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
		Long: `~/.rmia/config.json holds the region the CLI talks to, what its platform gave for signing
in, your organization and the business unit of rmia set-bu. It holds no secret: the session is in
~/.rmia/credentials.json.`,
		Example: `  rmia config init --region eu
  rmia config show`,
	}
	var region string
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Write the region the CLI talks to; the install script runs it",
		Long: `Sets the region the CLI talks to: https://<region>.platform.rmia.io, or platform.rmia.io
without --region. rmia asks that platform, at /api/cli, where to sign in and where its API is,
and writes it in ~/.rmia/config.json. The organization and the business unit are kept when the
region stays the same; sign in again after changing region. The servers of rmia remote and the
addons are in files of their own, which it does not touch.

Needs:    nothing; the platform of the region must answer at /api/cli.
Writes:   ~/.rmia/config.json; nothing is written when the platform does not answer.
Prints:   the region and its platform.
Again:    safe.
Next:     rmia login.`,
		Example: `  rmia config init
  rmia config init --region eu`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			next, err := config.ForRegion(region)
			if err != nil {
				return err
			}
			settings, err := d.Settings(cmd.Context(), next.PlatformURL)
			if err != nil {
				return err
			}
			next = next.With(settings)
			// The organization and the business unit hold as long as the platform is the same.
			if _, err := updateContext(cmd.Context(), d, func(current *config.Context) {
				if current.PlatformURL == next.PlatformURL {
					next.Org, next.BusinessUnit, next.BusinessUnits, next.Environment = current.Org, current.BusinessUnit, current.BusinessUnits, current.Environment
				}
				*current = next
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Region %s (%s). Sign in with: rmia login\n", config.FirstOf(next.Region, "default"), next.PlatformURL)
			return nil
		},
	}
	initCmd.Flags().StringVar(&region, "region", "", "region of the platform, such as eu (default platform.rmia.io)")

	show := &cobra.Command{
		Use:     "show",
		Short:   "Print ~/.rmia/config.json",
		Long:    "Prints the context the commands use: region, platform, sign-in service, API, organization and business unit.",
		Example: "  rmia config show",
		Args:    cobra.NoArgs,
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
