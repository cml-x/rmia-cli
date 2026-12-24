package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/spf13/cobra"
)

type sourceAnswer struct {
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Deployed    bool   `json:"deployed"`
	// Mode is project, for routes built from a project, or inline.
	Mode    string        `json:"mode"`
	Project string        `json:"project,omitempty"`
	URL     string        `json:"url,omitempty"`
	Branch  string        `json:"branch,omitempty"`
	Tag     string        `json:"tag,omitempty"`
	Commit  string        `json:"commit,omitempty"`
	Routes  []routeSource `json:"routes,omitempty"`
	Image   string        `json:"image,omitempty"`
	Note    string        `json:"note,omitempty"`
}

func (a *sourceAnswer) of(git *gitOrigin, routes []routeSource) {
	if git == nil || git.URL == "" {
		a.Mode, a.Routes = "inline", routes
		return
	}
	a.Mode, a.URL, a.Branch, a.Tag, a.Commit = "project", git.URL, git.Branch, git.Tag, git.Commit
	if at, err := url.Parse(git.URL); err == nil && at.User != nil {
		at.User = nil
		a.URL = at.String()
	}
	a.Project = strings.TrimSuffix(path.Base(strings.TrimRight(git.URL, "/")), ".git")
}

func newWorkloadSourceCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "source <name>",
		Short: "Show the routes " + k.a() + " was deployed from",
		Long: k.longOf("Shows what is deployed in the environment: the route files when they were given inline, or the\n"+
			"project with its branch and the commit built, or its tag. When the "+k.one+" is not deployed there,\n"+
			"what its settings hold is shown instead, and deployed is false.",
			k.needs(), "nothing.", "the source; with -o json, the route files whole.", "",
			"rmia project read <project> <path>, for a file of the project."),
		Example: "  " + k.path + " source <name>\n  " + k.path + " source <name> -o json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			at, component, deployed, err := findDeployed(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			answer := sourceAnswer{Name: component, Environment: t.env, Deployed: deployed.Present}
			if deployed.Present {
				git := deployed.Object.Spec.Git
				// Built from a commit, the integration keeps the branch in an annotation.
				if git != nil && git.Branch == "" && git.Tag == "" {
					git.Branch = deployed.Object.Metadata.Annotations["git.branch"]
				}
				answer.of(git, deployed.Object.Spec.Sources)
				answer.Image = deployed.Object.Status.Image
				if answer.Branch != "" && answer.Commit == "" {
					answer.Note = "The commit built is not known: the integration was deployed before the platform kept it."
				}
			} else {
				var current struct {
					Properties json.RawMessage `json:"properties"`
				}
				if err := t.call(cmd.Context(), http.MethodGet, t.path("/platform/v1/%s/%s/components/%s", at.collection, at.app, component), nil, &current); err != nil {
					return err
				}
				settings, err := componentProperties(current.Properties)
				if err != nil {
					return fmt.Errorf("the settings of %s cannot be read: %w", component, err)
				}
				var written struct {
					Git     *gitOrigin    `json:"git"`
					Sources []routeSource `json:"sources"`
				}
				data, _ := json.Marshal(settings)
				if err := json.Unmarshal(data, &written); err != nil {
					return fmt.Errorf("the settings of %s cannot be read: %w", component, err)
				}
				answer.of(written.Git, written.Sources)
				answer.Note = "Not deployed in this environment: this is what its settings hold."
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				if answer.Mode == "project" {
					fmt.Fprintf(w, "%s is built from the project %s\n", component, answer.Project)
					fmt.Fprintf(w, "  address  %s\n  branch   %s\n  tag      %s\n  commit   %s\n", answer.URL, orDash(answer.Branch), orDash(answer.Tag), orDash(answer.Commit))
				} else {
					fmt.Fprintf(w, "%s has its routes inline\n", component)
				}
				fmt.Fprintf(w, "  image    %s\n", orDash(answer.Image))
				if answer.Note != "" {
					fmt.Fprintf(w, "  %s\n", answer.Note)
				}
				for _, route := range answer.Routes {
					fmt.Fprintf(w, "\n--- %s\n%s\n", route.Name, strings.TrimRight(route.Content, "\n"))
				}
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}
