package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/cml-x/rmia-cli/internal/prompt"
)

// businessUnitNameLength is the longest name of a business unit, as the platform accepts it.
const businessUnitNameLength = 12

// listUnits reads the business units of the organization and keeps them in the context.
func listUnits(ctx context.Context, d Deps, c *config.Context) ([]config.Named, error) {
	if d.BusinessUnits == nil {
		return nil, errors.New("the business units cannot be read here")
	}
	lister, err := d.BusinessUnits()
	if err != nil {
		return nil, err
	}
	units, err := lister.BusinessUnits(ctx)
	if err != nil {
		return nil, err
	}
	c.BusinessUnits = units
	return units, nil
}

// unitLabels are the lines of a list of business units: the name, then the id.
func unitLabels(units []config.Named) []string {
	width := 0
	for _, u := range units {
		width = max(width, utf8.RuneCountInString(u.Name))
	}
	labels := make([]string, len(units))
	for i, u := range units {
		labels[i] = fmt.Sprintf("%-*s  %s", width, u.Name, u.ID)
	}
	return labels
}

func indexOfUnit(units []config.Named, chosen *config.Named) int {
	for i, u := range units {
		if chosen != nil && u.ID == chosen.ID {
			return i
		}
	}
	return -1
}

// useUnit makes a business unit the one the commands act in, as choosing it in the console does:
// another business unit drops the environment, and the platform prepares the business unit and
// the user in it.
func useUnit(ctx context.Context, d Deps, w io.Writer, c *config.Context, unit config.Named) {
	if c.BusinessUnit == nil || c.BusinessUnit.ID != unit.ID {
		c.Environment = nil
	}
	c.BusinessUnit = &unit
	if err := prepareUnit(ctx, d, unit.ID); err != nil {
		fmt.Fprintf(w, "The platform could not prepare %s yet (%v); the console does it when you open it.\n", unit.Name, err)
	}
}

// prepareUnit asks the platform for what the console asks once a business unit is chosen: the
// business unit provisioned, and the user known in it.
func prepareUnit(ctx context.Context, d Deps, unit string) error {
	if d.API == nil || d.Credentials == nil {
		return errors.New("the platform cannot be reached here")
	}
	api, err := d.API()
	if err != nil {
		return err
	}
	path := "/core/setup/projects/" + unit + "/provision"
	if err := api.Call(ctx, http.MethodPost, path, unit, map[string]any{"projectName": unit}, nil); err != nil {
		return err
	}
	creds, err := d.Credentials.Load()
	if err != nil {
		return err
	}
	claims := creds.UserClaims()
	self := map[string]any{
		"email":       claim(claims, "email"),
		"displayName": claim(claims, "name"),
		"userName":    claim(claims, "preferred_username"),
	}
	return api.Call(ctx, http.MethodPost, "/core/setup/users/self/ensure?check=vsc,velaux", unit, self, nil)
}

// createUnit creates a business unit as the console does, through the auth-server API of the
// platform. The name is written in capitals.
func createUnit(ctx context.Context, d Deps, c config.Context, name string) (config.Named, error) {
	name = strings.ToUpper(strings.TrimSpace(name))
	if name == "" {
		return config.Named{}, errors.New("give a name to the business unit")
	}
	if utf8.RuneCountInString(name) > businessUnitNameLength {
		return config.Named{}, fmt.Errorf("a business unit name has at most %d characters", businessUnitNameLength)
	}
	if d.API == nil {
		return config.Named{}, errors.New("the platform cannot be reached here")
	}
	api, err := d.API()
	if err != nil {
		return config.Named{}, err
	}
	var answer struct {
		Data config.Named `json:"data"`
	}
	address := strings.TrimRight(c.PlatformURL, "/") + "/api/auth-server/business-units"
	if err := api.Call(ctx, http.MethodPost, address, "", map[string]string{"name": name}, &answer); err != nil {
		return config.Named{}, err
	}
	if answer.Data.ID == "" {
		return config.Named{}, errors.New("the platform created no business unit")
	}
	return answer.Data, nil
}

// settleUnit makes sure the context names a business unit of the organization: the one already
// chosen while it exists; else the only one; else the one the person chooses in the list; with
// none, a first one the person names. With nobody to ask, it says what to run.
func settleUnit(ctx context.Context, d Deps, w io.Writer, c *config.Context) error {
	units, err := listUnits(ctx, d, c)
	if err != nil {
		return err
	}
	if i := indexOfUnit(units, c.BusinessUnit); i >= 0 {
		c.BusinessUnit = &units[i]
		return nil
	}
	c.BusinessUnit, c.Environment = nil, nil
	switch {
	case len(units) == 1:
		useUnit(ctx, d, w, c, units[0])
		fmt.Fprintf(w, "Business unit %s, the only one of %s\n", named(c.BusinessUnit, ""), named(c.Org, "your organization"))
	case len(units) == 0 && d.Prompt == nil:
		fmt.Fprintln(w, "Your organization has no business unit yet. Create one with: rmia bu create <name>")
	case len(units) == 0:
		name, err := d.Prompt.Ask(fmt.Sprintf("Your organization has no business unit yet. Name of the first one, %d characters at most: ", businessUnitNameLength))
		if err != nil || name == "" {
			fmt.Fprintln(w, "No business unit created. Create one later with: rmia bu create <name>")
			return nil
		}
		unit, err := createUnit(ctx, d, *c, name)
		if err != nil {
			return err
		}
		c.BusinessUnits = append(c.BusinessUnits, unit)
		useUnit(ctx, d, w, c, unit)
		fmt.Fprintf(w, "Business unit %s created\n", named(&unit, ""))
	case d.Prompt == nil:
		fmt.Fprintf(w, "Choose a business unit with: rmia set-bu <name or id>\n%s\n", strings.Join(unitLabels(units), "\n"))
	default:
		i, err := d.Prompt.Choose("Business unit", unitLabels(units), 0)
		if errors.Is(err, prompt.ErrCancelled) {
			fmt.Fprintln(w, "No business unit chosen. Choose one later with: rmia switch-bu")
			return nil
		}
		if err != nil {
			return err
		}
		useUnit(ctx, d, w, c, units[i])
		fmt.Fprintf(w, "Business unit %s\n", named(c.BusinessUnit, ""))
	}
	return nil
}

// envLabels are the lines of a list of environments: the alias, the name, then the type.
func envLabels(envs []environment) []string {
	width := 0
	for _, e := range envs {
		width = max(width, utf8.RuneCountInString(e.Alias))
	}
	labels := make([]string, len(envs))
	for i, e := range envs {
		labels[i] = fmt.Sprintf("%-*s  %s  %s", width, e.Alias, e.Name, typeLabel(e.Type))
	}
	return labels
}

func namedEnv(e environment) *config.Named { return &config.Named{ID: e.Name, Name: e.Alias} }

// settleEnv does for the environment what settleUnit does for the business unit. With none, the
// person may create one by giving its alias, on the target chosen.
func settleEnv(ctx context.Context, d Deps, w io.Writer, c *config.Context) error {
	if c.BusinessUnit == nil || d.API == nil {
		return nil
	}
	api, err := d.API()
	if err != nil {
		return err
	}
	t := target{api: api, businessUnit: c.BusinessUnit.ID}
	envs, err := listEnvironments(ctx, t)
	if err != nil {
		return err
	}
	for _, e := range envs {
		if c.Environment != nil && e.Name == c.Environment.ID {
			c.Environment = namedEnv(e)
			return nil
		}
	}
	c.Environment = nil
	switch {
	case len(envs) == 1:
		c.Environment = namedEnv(envs[0])
		fmt.Fprintf(w, "Environment %s, the only one of %s\n", environmentShown(c.Environment), c.BusinessUnit.Name)
	case len(envs) == 0 && d.Prompt == nil:
		fmt.Fprintf(w, "%s has no environment yet. Create one with: rmia env create --alias <alias> --target <target> --use\n", c.BusinessUnit.Name)
	case len(envs) == 0:
		return offerEnvironment(ctx, d, w, c, t)
	case d.Prompt == nil:
		fmt.Fprintf(w, "Choose an environment with: rmia set-env <alias or name>\n%s\n", strings.Join(envLabels(envs), "\n"))
	default:
		i, err := d.Prompt.Choose("Environment", envLabels(envs), 0)
		if errors.Is(err, prompt.ErrCancelled) {
			fmt.Fprintln(w, "No environment chosen. Choose one later with: rmia switch-env")
			return nil
		}
		if err != nil {
			return err
		}
		c.Environment = namedEnv(envs[i])
		fmt.Fprintf(w, "Environment %s\n", environmentShown(c.Environment))
	}
	return nil
}

// offerEnvironment asks the person for the alias of a first environment, and its target when
// the business unit has several.
func offerEnvironment(ctx context.Context, d Deps, w io.Writer, c *config.Context, t target) error {
	hint := "Create one later with: rmia env create --alias <alias> --target <target> --use"
	alias, err := d.Prompt.Ask(fmt.Sprintf("%s has no environment yet. Alias of the first one, empty to skip: ", c.BusinessUnit.Name))
	if err != nil || alias == "" {
		fmt.Fprintln(w, "No environment created. "+hint)
		return nil
	}
	targets, err := listTargets(ctx, t)
	if err != nil {
		return err
	}
	var chosen targetEntry
	switch len(targets) {
	case 0:
		fmt.Fprintf(w, "%s has no target to place an environment on: rmia target create, then rmia env create.\n", c.BusinessUnit.Name)
		return nil
	case 1:
		chosen = targets[0]
	default:
		labels := make([]string, len(targets))
		for i, target := range targets {
			labels[i] = fmt.Sprintf("%s  %s/%s", config.FirstOf(target.Alias, target.Name), target.Cluster.ClusterName, target.Cluster.Namespace)
		}
		i, err := d.Prompt.Choose("Target of the environment", labels, 0)
		if err != nil {
			fmt.Fprintln(w, "No environment created. "+hint)
			return nil
		}
		chosen = targets[i]
	}
	created, err := createEnvironment(ctx, t, environmentRequest{alias: alias, kind: "sandbox", target: chosen.Name})
	if err != nil {
		return err
	}
	c.Environment = namedEnv(created)
	fmt.Fprintf(w, "Environment %s created on %s\n", environmentShown(c.Environment), config.FirstOf(chosen.Alias, chosen.Name))
	return nil
}
