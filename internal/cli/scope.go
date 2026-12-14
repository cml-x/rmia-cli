package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/config"
)

// scope is where a command acts: a business unit, and for most commands an environment of it.
// The flags come first, then what rmia set-bu and rmia set-env recorded.
type scope struct {
	businessUnit, env string
}

func (s *scope) bindBusinessUnit(cmd *cobra.Command) {
	cmd.Flags().StringVar(&s.businessUnit, "business-unit", "", "business unit id to act in (default the one of rmia set-bu)")
}

func (s *scope) bindEnv(cmd *cobra.Command) {
	s.bindBusinessUnit(cmd)
	cmd.Flags().StringVar(&s.env, "env", "", "environment to act in, by its name or its alias (default the one of rmia set-env)")
}

func (s *scope) unit(store ContextStore) (string, error) {
	if s.businessUnit != "" {
		return s.businessUnit, nil
	}
	c, err := store.Load()
	if err != nil {
		return "", err
	}
	if c.BusinessUnit != nil && c.BusinessUnit.ID != "" {
		return c.BusinessUnit.ID, nil
	}
	return "", errors.New("no business unit chosen: run rmia set-bu <business unit>, or give --business-unit")
}

// target is the API, the business unit and the environment of a command acting in an environment.
type target struct {
	api          PlatformAPI
	businessUnit string
	env          string
}

func (t target) path(format string, args ...any) string {
	escaped := make([]any, len(args))
	for i, arg := range args {
		escaped[i] = url.PathEscape(fmt.Sprint(arg))
	}
	return fmt.Sprintf(format, escaped...)
}

func (t target) call(ctx context.Context, method, path string, in, out any) error {
	return t.api.Call(ctx, method, path, t.businessUnit, in, out)
}

// inUnit gives the API and the business unit of a command acting in a business unit.
func (s *scope) inUnit(d Deps) (target, error) {
	unit, err := s.unit(d.Context)
	if err != nil {
		return target{}, err
	}
	api, err := d.API()
	if err != nil {
		return target{}, err
	}
	return target{api: api, businessUnit: unit}, nil
}

// inEnv gives the API, the business unit and the name of the environment, an alias given with
// --env being looked up among the environments of the business unit.
func (s *scope) inEnv(ctx context.Context, d Deps) (target, error) {
	t, err := s.inUnit(d)
	if err != nil {
		return target{}, err
	}
	if s.env == "" {
		c, err := d.Context.Load()
		if err != nil {
			return target{}, err
		}
		if c.Environment == nil || c.Environment.ID == "" {
			return target{}, errors.New("no environment chosen: run rmia set-env <environment>, or give --env")
		}
		t.env = c.Environment.ID
		return t, nil
	}
	env, err := findEnvironment(ctx, t, s.env)
	if err != nil {
		return target{}, err
	}
	t.env = env.Name
	return t, nil
}

// environment is an environment as the API lists it.
type environment struct {
	Name        string `json:"name"`
	Alias       string `json:"alias"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Targets     []struct {
		Name  string `json:"name"`
		Alias string `json:"alias,omitempty"`
	} `json:"targets"`
}

// typeLabel is the type the console shows: sandbox when none is set.
func typeLabel(kind string) string {
	if kind == "" {
		return "sandbox"
	}
	return kind
}

// listEnvironments gives the environments the console lists: those the platform made itself
// (type cloud) are left out.
func listEnvironments(ctx context.Context, t target) ([]environment, error) {
	var answer struct {
		Envs []environment `json:"envs"`
	}
	if err := t.call(ctx, http.MethodGet, "/cloud/v1/environments", nil, &answer); err != nil {
		return nil, err
	}
	shown := answer.Envs[:0]
	for _, env := range answer.Envs {
		if env.Type != "cloud" {
			shown = append(shown, env)
		}
	}
	return shown, nil
}

// findEnvironment finds an environment by its name, else by its alias, case aside.
func findEnvironment(ctx context.Context, t target, wanted string) (environment, error) {
	envs, err := listEnvironments(ctx, t)
	if err != nil {
		return environment{}, err
	}
	var byAlias []environment
	for _, env := range envs {
		if env.Name == wanted {
			return env, nil
		}
		if strings.EqualFold(env.Alias, wanted) {
			byAlias = append(byAlias, env)
		}
	}
	switch len(byAlias) {
	case 1:
		return byAlias[0], nil
	case 0:
		names := make([]string, len(envs))
		for i, env := range envs {
			names[i] = environmentShown(&config.Named{ID: env.Name, Name: env.Alias})
		}
		if len(names) == 0 {
			return environment{}, fmt.Errorf("no environment %q: the business unit has none yet (rmia env create)", wanted)
		}
		return environment{}, fmt.Errorf("no environment %q in the business unit; there are: %s", wanted, strings.Join(names, ", "))
	default:
		return environment{}, fmt.Errorf("several environments have the alias %q: give its name", wanted)
	}
}

func environmentShown(n *config.Named) string {
	if n == nil {
		return "none, choose one with rmia set-env <environment>"
	}
	if n.Name == "" {
		return n.ID
	}
	return fmt.Sprintf("%s (%s)", n.Name, n.ID)
}
