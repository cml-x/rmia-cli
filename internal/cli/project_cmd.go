package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/project"
	"github.com/spf13/cobra"
)

// The projects of a business unit are the repositories of its Git source, kept by the project
// service (/assets/v1), as the Projects pages of the console keep them.

type repository struct {
	Name          string `json:"name"`
	Title         string `json:"title,omitempty"`
	FullName      string `json:"full_name"`
	Description   string `json:"description"`
	Private       bool   `json:"private"`
	Archived      bool   `json:"archived"`
	Empty         bool   `json:"empty"`
	DefaultBranch string `json:"default_branch"`
	CloneURL      string `json:"clone_url"`
	HTMLURL       string `json:"html_url"`
	UpdatedAt     string `json:"updated_at"`
	Template      bool   `json:"template"`
}

type gitSource struct {
	Provider    string `json:"provider"`
	AuthType    string `json:"auth_type"`
	GitURL      string `json:"git_url"`
	GroupPath   string `json:"group_path"`
	Username    string `json:"username,omitempty"`
	HasPassword bool   `json:"has_password"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

// The sources of templates, as the console's template picker has them: the index of each.
var templateSources = []struct{ key, label, index string }{
	{"custom", "Custom", ""},
	{"rmia", "RMIA", "camelx-io"},
	{"apache", "Camel Main", "camel-apache-org"},
}

type templateHit struct {
	Name                  string   `json:"name"`
	Title                 string   `json:"title,omitempty"`
	FullName              string   `json:"fullName"`
	Category              string   `json:"category,omitempty"`
	Description           string   `json:"description,omitempty"`
	RepositoryDescription string   `json:"repositoryDescription,omitempty"`
	Topics                []string `json:"topics,omitempty"`
	Source                string   `json:"source"`
}

// projectName is the rule of the console's form: lowercased as typed, a letter or a digit
// first, then letters, digits, dashes, dots and underscores, 100 characters at most.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func checkProjectName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "", errors.New("give the project a name")
	}
	if len(name) > 100 {
		return "", errors.New("a project name is 100 characters at most")
	}
	if !projectName.MatchString(name) {
		return "", errors.New("a project name starts with a letter or a digit, then letters, digits, dashes, dots and underscores")
	}
	return name, nil
}

func readGitSource(ctx context.Context, t target) (*gitSource, error) {
	var answer struct {
		Data gitSource `json:"data"`
	}
	err := t.call(ctx, http.MethodGet, t.path("/assets/v1/%s/secrets", t.businessUnit), nil, &answer)
	var apiErr *platform.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &answer.Data, nil
}

// ensureGitSource does what the Projects page does on opening: a business unit without a Git
// source gets the Managed Git Provider.
func ensureGitSource(ctx context.Context, t target, w io.Writer) error {
	source, err := readGitSource(ctx, t)
	if err != nil || source != nil {
		return err
	}
	err = t.call(ctx, http.MethodPost, t.path("/assets/v1/%s/secrets", t.businessUnit), map[string]any{"provider": "DEFAULT"}, nil)
	var apiErr *platform.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict {
		return nil
	}
	if err != nil {
		return fmt.Errorf("this business unit has no Git source and the Managed Git Provider could not be set up (%v): choose one with rmia project git-source set", err)
	}
	fmt.Fprintln(w, "This business unit had no Git source: the Managed Git Provider is set up for it.")
	return nil
}

func readRepository(ctx context.Context, t target, name string) (repository, error) {
	var answer struct {
		Data repository `json:"data"`
	}
	err := t.call(ctx, http.MethodGet, t.path("/assets/v1/repositories/%s/%s", t.businessUnit, name), nil, &answer)
	return answer.Data, err
}

// fetchProject writes the files of a project in dir. A project just made from a template may
// not have its files yet (GitLab copies them after answering): the download is tried again for
// up to a minute while the platform says the project is empty.
func fetchProject(ctx context.Context, t target, name, ref, dir string, w io.Writer) error {
	path := t.path("/assets/v1/repositories/%s/%s/archive", t.businessUnit, name)
	if ref != "" {
		path += "?ref=" + url.QueryEscape(ref)
	}
	deadline := time.Now().Add(time.Minute)
	for {
		data, _, err := t.api.Download(ctx, path, t.businessUnit)
		var apiErr *platform.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(fetchRetry):
				continue
			}
		}
		if err != nil {
			return err
		}
		count, err := project.Extract(data, dir)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "%d files of %s written in %s\n", count, name, dir)
		return nil
	}
}

var fetchRetry = 5 * time.Second

func newProjectCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Create, fetch and list the projects of a business unit, and choose their Git source",
		Long: `A project is a repository of the Git source of the business unit: the Managed Git Provider of
the platform, or a GitLab, GitHub or Gitea of yours. These commands do what the Projects pages
of the console do. A project is made from a template (rmia project templates) or empty, and its
files are written in a folder of the current directory, ready to be changed.`,
		Example: `  rmia project templates --query kafka
  rmia project create orders --template camelx.io/kafka-to-http
  rmia project fetch orders
  rmia project list`,
	}
	cmd.AddCommand(
		newProjectListCommand(d), newProjectTemplatesCommand(d), newProjectCreateCommand(d), newProjectInitCommand(d),
		newProjectFetchCommand(d), newProjectPushCommand(d), newProjectFilesCommand(d), newProjectReadCommand(d), newProjectWriteCommand(d), newProjectValidateCommand(d), newProjectHistoryCommand(d), newProjectDiffCommand(d),
		newProjectReleaseCommand(d), newProjectReleasesCommand(d), newProjectWikiCommand(d),
		newProjectCatalogCommand(d), newProjectSchemaCommand(d), newProjectFromSchemaCommand(d), newProjectDeleteCommand(d), newGitSourceCommand(d),
	)
	return cmd
}

func newProjectListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the projects of the business unit",
		Long: `Lists the repositories of the Git source of the business unit, as the Projects page: name,
visibility, default branch, last change and description. A business unit without a Git source
gets the Managed Git Provider, as when the page is opened.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the Managed Git Provider, when the business unit has no Git source.
Prints:   one line per project; with -o json, the repositories as the platform gives them.`,
		Example: `  rmia project list
  rmia project list -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			if err := ensureGitSource(cmd.Context(), t, cmd.ErrOrStderr()); err != nil {
				return err
			}
			var answer struct {
				Data []repository `json:"data"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, t.path("/assets/v1/repositories/%s", t.businessUnit)+"?limit=500", nil, &answer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, answer.Data, func() {
				if len(answer.Data) == 0 {
					fmt.Fprintln(w, "No project yet. Create one with: rmia project create <name> --template <template>")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tVISIBILITY\tBRANCH\tUPDATED\tDESCRIPTION")
				for _, repo := range answer.Data {
					visibility := "public"
					if repo.Private {
						visibility = "private"
					}
					if repo.Archived {
						visibility += ", archived"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", repo.Name, visibility, orDash(repo.DefaultBranch), orDash(repo.UpdatedAt), orDash(repo.Description))
				}
				tw.Flush()
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newProjectTemplatesCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var source, query string
	cmd := &cobra.Command{
		Use:   "templates",
		Short: "List the templates a project can be made from",
		Long: `Lists the templates, as the console's template picker: those of the business unit (custom),
those of RMIA (rmia) and those of Apache Camel (apache), grouped by category. The TEMPLATE
column is what to give to rmia project create --template.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one line per template; with -o json, the templates with their source.`,
		Example: `  rmia project templates
  rmia project templates --source rmia --query kafka -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if source != "all" && !contains([]string{"custom", "rmia", "apache"}, source) {
				return errors.New("--source is all, custom, rmia or apache")
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			hits, err := searchTemplates(cmd.Context(), t, source, query)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, hits, func() {
				if len(hits) == 0 {
					fmt.Fprintln(w, "No template found")
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "TEMPLATE\tTITLE\tSOURCE\tCATEGORY\tDESCRIPTION")
				for _, hit := range hits {
					title := orElseText(hit.Title, hit.Name)
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", hit.FullName, title, hit.Source, orDash(hit.Category), orDash(orElseText(hit.Description, hit.RepositoryDescription)))
				}
				tw.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&source, "source", "all", "all, custom (the business unit's), rmia or apache")
	cmd.Flags().StringVar(&query, "query", "", "words the templates are searched for")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func orElseText(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// searchTemplates asks the search of the platform, one query per source, as the picker does,
// with the card Blank Routes first. The search answers each index on its own: one the business
// unit does not have yet is left out.
func searchTemplates(ctx context.Context, t target, source, query string) ([]templateHit, error) {
	var queries []map[string]any
	labels := map[string]string{}
	for _, src := range templateSources {
		if source != "all" && source != src.key {
			continue
		}
		index := src.index
		if index == "" {
			index = t.businessUnit
		}
		labels[index] = src.label
		queries = append(queries, map[string]any{
			"indexUid": index, "q": query, "filter": `asset_type = "template"`,
			"facets": []string{"topics"}, "limit": 100, "offset": 0,
		})
	}
	var answer struct {
		Results []struct {
			IndexUID string        `json:"indexUid"`
			Hits     []templateHit `json:"hits"`
		} `json:"results"`
	}
	if err := t.api.Call(ctx, http.MethodPost, "/assets/v1/multi-search", "", map[string]any{"queries": queries}, &answer); err != nil {
		return nil, err
	}
	var hits []templateHit
	if source == "all" || source == "rmia" {
		blank := "Blank Routes"
		if query == "" || strings.Contains(strings.ToLower(blank), strings.ToLower(query)) {
			hits = append(hits, templateHit{Name: "blank", Title: blank, FullName: "camelx.io/blank", Source: "RMIA", Description: "An empty integration with Camel routes, to start from nothing."})
		}
	}
	for _, result := range answer.Results {
		for _, hit := range result.Hits {
			if hit.FullName == "camelx.io/blank" {
				continue
			}
			hit.Source = orElseText(labels[result.IndexUID], result.IndexUID)
			hits = append(hits, hit)
		}
	}
	return hits, nil
}

func newProjectCreateCommand(d Deps) *cobra.Command {
	var s scope
	var templateName, description, dir string
	var noFetch bool
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a project, from a template or empty, and write its files here",
		Long: `Creates a private project in the Git source of the business unit, as the console does: from a
template (--template, as rmia project templates lists them), with its files, topics and
labels; without --template, empty, with a first commit. The name is lowercased, starts with a
letter or a digit, then letters, digits, dashes, dots and underscores, 100 characters at most.

Then its files are written in ./<name>, or in --dir, which must be absent or empty; --no-fetch
leaves them on the platform. A business unit without a Git source gets the Managed Git
Provider, as in the console.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the project in the Git source; its files in the folder, without --no-fetch.
Prints:   the project, then the folder its files are in.
Again:    refused: the name is taken. Get its files with rmia project fetch <name>.
Next:     change the files, then rmia project push.`,
		Example: `  rmia project create orders --template camelx.io/kafka-to-http
  rmia project create billing --template camelx.io/blank --dir ./billing-routes
  rmia project create sandbox --no-fetch`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := checkProjectName(args[0])
			if err != nil {
				return err
			}
			if dir == "" {
				dir = name
			}
			if !noFetch {
				if err := mustBeFree(dir); err != nil {
					return err
				}
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if err := ensureGitSource(cmd.Context(), t, cmd.ErrOrStderr()); err != nil {
				return err
			}
			var created struct {
				Data repository `json:"data"`
			}
			if templateName != "" {
				if created.Data, err = generateProject(cmd.Context(), t, name, templateName, description); err != nil {
					return err
				}
				fmt.Fprintf(w, "Project %s created from %s\n", created.Data.Name, templateName)
			} else {
				body := map[string]any{"name": name, "private": true, "auto_init": true}
				if description != "" {
					body["description"] = description
				}
				if err := t.call(cmd.Context(), http.MethodPost, t.path("/assets/v1/repositories/%s", t.businessUnit), body, &created); err != nil {
					return err
				}
				fmt.Fprintf(w, "Project %s created, empty\n", created.Data.Name)
			}
			if noFetch {
				fmt.Fprintf(w, "Get its files with: rmia project fetch %s\n", created.Data.Name)
				return nil
			}
			return fetchProject(cmd.Context(), t, orElseText(created.Data.Name, name), "", dir, w)
		},
	}
	cmd.Flags().StringVar(&templateName, "template", "", "template to start from, <owner>/<name> as rmia project templates lists it (default: an empty project)")
	cmd.Flags().StringVar(&description, "description", "", "description of the project")
	cmd.Flags().StringVar(&dir, "dir", "", "folder to write the files in, absent or empty (default ./<name>)")
	cmd.Flags().BoolVar(&noFetch, "no-fetch", false, "create the project only, without writing its files here")
	s.bindBusinessUnit(cmd)
	return cmd
}

func generateProject(ctx context.Context, t target, name, template, description string) (repository, error) {
	var created struct {
		Data repository `json:"data"`
	}
	owner, repo, ok := strings.Cut(template, "/")
	if !ok || owner == "" || repo == "" {
		return created.Data, errors.New("give the template as <owner>/<name>, as rmia project templates lists it")
	}
	body := map[string]any{
		"name": name, "owner": t.businessUnit, "private": true,
		"git_content": true, "git_hooks": true, "topics": true, "labels": true,
	}
	if description != "" {
		body["description"] = description
	}
	err := t.call(ctx, http.MethodPost, t.path("/assets/v1/repositories/%s/%s/generate", owner, repo), body, &created)
	return created.Data, err
}

// mustBeFree refuses a folder that holds files, before anything is created on the platform.
func mustBeFree(dir string) error {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not empty: give another folder with --dir, or create with --no-fetch", dir)
	}
	return nil
}

func newProjectFetchCommand(d Deps) *cobra.Command {
	var s scope
	var ref, dir string
	cmd := &cobra.Command{
		Use:   "fetch <name>",
		Short: "Write the files of an existing project here",
		Long: `Downloads the files of a project, of its default branch or of --ref, and writes them in
./<name>, or in --dir, which must be absent or empty: nothing on disk is overwritten.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the files of the project in the folder.
Prints:   how many files were written, and where.
Again:    refused while the folder holds files: remove it, or give another --dir.
Next:     change the files, then rmia project push.`,
		Example: `  rmia project fetch orders
  rmia project fetch orders --ref release-1.2 --dir ./orders-1.2`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if dir == "" {
				dir = args[0]
			}
			if err := mustBeFree(dir); err != nil {
				return err
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			return fetchProject(cmd.Context(), t, args[0], ref, dir, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "", "branch, tag or commit (default: the default branch)")
	cmd.Flags().StringVar(&dir, "dir", "", "folder to write the files in, absent or empty (default ./<name>)")
	s.bindBusinessUnit(cmd)
	return cmd
}

func newProjectDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a project and everything in its repository",
		Long: `Deletes the repository of a project from the Git source, as the console does after its
confirmation: code, history and releases are lost for good. --yes stands for that confirmation.
The files written on disk stay.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   removes the repository.
Prints:   that the project is deleted.
Again:    a project already deleted is not found.`,
		Example: `  rmia project delete sandbox --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return fmt.Errorf("deleting %s cannot be undone: its code, history and releases are lost. Add --yes to delete it", args[0])
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			if err := t.call(cmd.Context(), http.MethodDelete, t.path("/assets/v1/repositories/%s/%s", t.businessUnit, args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Project %s deleted\n", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion, which cannot be undone")
	s.bindBusinessUnit(cmd)
	return cmd
}

func newGitSourceCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "git-source",
		Short: "Show or choose the Git source the projects of the business unit live in",
		Long: `The Git source of a business unit holds its projects: the Managed Git Provider of the platform,
or a GitLab, GitHub or Gitea of yours, reached with an access token. These commands do what the
Git source page of the console does. Changing it does not move the projects already made.`,
		Example: `  rmia project git-source show
  rmia project git-source set --provider managed
  rmia project git-source set --provider gitlab --group acme/integrations`,
	}
	cmd.AddCommand(newGitSourceShowCommand(d), newGitSourceSetCommand(d))
	return cmd
}

func newGitSourceShowCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show the Git source of the business unit",
		Long: `Shows the Git source of the business unit: provider, address, organization or group, how it
signs in. The token or password is never shown.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   the Git source, or that there is none; with -o json, what the platform answered.`,
		Example: `  rmia project git-source show`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			source, err := readGitSource(cmd.Context(), t)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, source, func() {
				if source == nil {
					fmt.Fprintln(w, "No Git source. Choose one with: rmia project git-source set --provider managed")
					return
				}
				provider := source.Provider
				if provider == "DEFAULT" {
					provider = "Managed Git Provider"
				}
				fmt.Fprintf(w, "provider   %s\n", provider)
				fmt.Fprintf(w, "address    %s\n", orDash(source.GitURL))
				fmt.Fprintf(w, "group      %s\n", orDash(source.GroupPath))
				fmt.Fprintf(w, "sign-in    %s\n", strings.ToLower(orDash(source.AuthType)))
				if source.Username != "" {
					fmt.Fprintf(w, "username   %s\n", source.Username)
				}
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

var providers = map[string]string{"managed": "DEFAULT", "gitlab": "GITLAB", "github": "GITHUB", "gitea": "GITEA"}

func newGitSourceSetCommand(d Deps) *cobra.Command {
	var s scope
	var provider, gitURL, group, username, auth string
	var tokenStdin bool
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Choose the Git source of the business unit",
		Long: `Chooses the Git source, as the Git source page of the console: the Managed Git Provider
(--provider managed), which needs nothing more, or a GitLab, GitHub or Gitea of yours. For
these, the organization or group the projects live in (--group), the address of the server
(--url; gitlab.com and github.com by default, required for Gitea) and the access token, read
from the variable RMIA_GIT_TOKEN or from the standard input with --token-stdin, never from the
command line. The platform tries the token on the group before keeping it.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   the Git source of the business unit, and its configuration in the Secret Manager.
Prints:   the Git source kept.
Again:    safe; replaces the Git source. Without a new token, the one kept stays.`,
		Example: `  rmia project git-source set --provider managed
  rmia project git-source set --provider gitlab --group acme/integrations
  rmia project git-source set --provider gitea --url https://git.example.com --group acme --token-stdin < token.txt`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			kind, ok := providers[provider]
			if !ok {
				return errors.New("--provider is managed, gitlab, github or gitea")
			}
			body := map[string]any{"provider": kind}
			if kind != "DEFAULT" {
				if auth != "token" && auth != "password" {
					return errors.New("--auth is token or password")
				}
				body["auth_type"] = strings.ToUpper(auth)
				if gitURL != "" {
					body["git_url"] = strings.TrimRight(gitURL, "/")
				}
				body["group_path"] = strings.Trim(strings.TrimSuffix(group, ".git"), "/")
				if username != "" {
					body["username"] = username
				}
				secret, err := readSecret(cmd.InOrStdin(), tokenStdin)
				if err != nil {
					return err
				}
				if secret != "" {
					body["password"] = secret
				}
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			err = t.call(cmd.Context(), http.MethodPost, t.path("/assets/v1/%s/secrets", t.businessUnit), body, nil)
			var apiErr *platform.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict {
				err = t.call(cmd.Context(), http.MethodPatch, t.path("/assets/v1/%s/secrets", t.businessUnit), body, nil)
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Git source of the business unit set to %s\n", provider)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&provider, "provider", "", "managed, gitlab, github or gitea")
	fl.StringVar(&gitURL, "url", "", "address of the Git server, such as https://git.example.com (default gitlab.com or github.com)")
	fl.StringVar(&group, "group", "", "organization or group the projects live in, such as acme/integrations")
	fl.StringVar(&username, "username", "", "user the password belongs to, with --auth password")
	fl.StringVar(&auth, "auth", "token", "token or password")
	fl.BoolVar(&tokenStdin, "token-stdin", false, "read the token or password from the standard input (default: the variable RMIA_GIT_TOKEN)")
	requireFlags(cmd, "provider")
	s.bindBusinessUnit(cmd)
	return cmd
}

func readSecret(in io.Reader, fromStdin bool) (string, error) {
	if !fromStdin {
		return os.Getenv("RMIA_GIT_TOKEN"), nil
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
