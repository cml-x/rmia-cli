package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/pom"
	"github.com/cml-x/rmia-cli/internal/project"
)

// The commands that work on the files of a project where they are, without a folder on the
// machine: those an agent uses through MCP. rmia project fetch and push work on a folder.

func branchOf(ctx context.Context, t target, name, asked string) (repository, string, error) {
	repo, err := readRepository(ctx, t, name)
	var apiErr *platform.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return repo, "", fmt.Errorf("no project %s in the business unit: rmia project list gives them", name)
	}
	return repo, orElseText(asked, orElseText(repo.DefaultBranch, "main")), err
}

// projectPath is a path of a file in a project, always written from its root.
func projectPath(given string) (string, error) {
	p := path.Clean(strings.ReplaceAll(strings.TrimSpace(given), "\\", "/"))
	if given == "" || p == "." || path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") || p == ".git" || strings.HasPrefix(p, ".git/") {
		return "", fmt.Errorf("%q is not the path of a file of the project, such as src/main/resources/orders.yaml", given)
	}
	return p, nil
}

func newProjectFilesCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var ref, query string
	var page, size int
	cmd := &cobra.Command{
		Use:   "files <name>",
		Short: "List the files of a project, without writing them here",
		Long: `Lists the files of a project by their path, on its default branch or at --ref. -q keeps the paths
that hold a text.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one path per line, then the total.
Next:     rmia project read <name> <path>.`,
		Example: `  rmia project files orders
  rmia project files orders --ref v1.2.0 -q .yaml`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if page < 1 || size < 1 || size > 100 {
				return errors.New("--page starts at 1 and --page-size goes from 1 to 100")
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			repo, at, err := branchOf(cmd.Context(), t, args[0], ref)
			if err != nil {
				return err
			}
			paths := []string{}
			if !repo.Empty {
				tree, err := remoteTree(cmd.Context(), t, args[0], at, project.Ignore{})
				if err != nil {
					return err
				}
				for p := range tree {
					if strings.Contains(strings.ToLower(p), strings.ToLower(query)) {
						paths = append(paths, p)
					}
				}
			}
			slices.Sort(paths)
			first := min((page-1)*size, len(paths))
			shown := paths[first:min(first+size, len(paths))]
			v := map[string]any{"project": args[0], "ref": at, "total": len(paths), "files": shown}
			w := cmd.OutOrStdout()
			return out.print(w, v, func() {
				for _, p := range shown {
					fmt.Fprintln(w, p)
				}
				fmt.Fprintf(w, "%d files in all at %s\n", len(paths), at)
			})
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "", "branch, tag or commit (default: the default branch)")
	cmd.Flags().StringVarP(&query, "query", "q", "", "keep the paths that hold this text")
	pageFlags(cmd, &page, &size, 100)
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newProjectReadCommand(d Deps) *cobra.Command {
	var s scope
	var ref string
	cmd := &cobra.Command{
		Use:   "read <name> <path>",
		Short: "Print one file of a project",
		Long: `Prints the content of one text file of a project, on its default branch or at --ref.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   the file as it is; refused when it is not text.
Next:     rmia project write <name> to change it.`,
		Example: `  rmia project read orders src/main/resources/orders.yaml
  rmia project read orders pom.xml --ref v1.2.0`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := projectPath(args[1])
			if err != nil {
				return err
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			_, at, err := branchOf(cmd.Context(), t, args[0], ref)
			if err != nil {
				return err
			}
			data, _, err := readRemote(cmd.Context(), t, args[0], at, p)
			if err != nil {
				return err
			}
			if !utf8.Valid(data) {
				return fmt.Errorf("%s is not a text file: get it with rmia project fetch %s", p, args[0])
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "", "branch, tag or commit (default: the default branch)")
	s.bindBusinessUnit(cmd)
	return cmd
}

// readRemote gives the content of a file and its sha.
func readRemote(ctx context.Context, t target, repo, ref, p string) ([]byte, string, error) {
	var answer struct {
		Data json.RawMessage `json:"data"`
	}
	err := t.call(ctx, http.MethodGet, contentsPath(t, repo, p, ref), nil, &answer)
	var apiErr *platform.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, "", fmt.Errorf("no file %s in %s at %s: rmia project files %s gives them", p, repo, ref, repo)
	}
	if err != nil {
		return nil, "", err
	}
	if strings.HasPrefix(strings.TrimSpace(string(answer.Data)), "[") {
		return nil, "", fmt.Errorf("%s is a folder: rmia project files %s gives its files", p, repo)
	}
	var file struct {
		SHA      string  `json:"sha"`
		Encoding string  `json:"encoding"`
		Content  *string `json:"content"`
	}
	if err := json.Unmarshal(answer.Data, &file); err != nil || file.Content == nil {
		return nil, "", fmt.Errorf("the platform did not give the content of %s", p)
	}
	if file.Encoding != "" && file.Encoding != "base64" {
		return []byte(*file.Content), file.SHA, nil
	}
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(*file.Content, "\n", ""))
	if err != nil {
		return nil, "", fmt.Errorf("the content of %s cannot be read: %w", p, err)
	}
	return data, file.SHA, nil
}

// edit is what a commit does to the files of a project: a nil content removes the file.
type edit map[string][]byte

func (e edit) put(p string, content []byte) error {
	if _, twice := e[p]; twice {
		return fmt.Errorf("%s is given twice", p)
	}
	e[p] = content
	return nil
}

func newProjectWriteCommand(d Deps) *cobra.Command {
	var s scope
	var message, branch string
	var files, moves, removes []string
	var regeneratePom bool
	cmd := &cobra.Command{
		Use:   "write <name>",
		Short: "Create, change, rename and delete files of a project, in one commit",
		Long: `Changes the files named and no other, in one commit with the message of -m, on the default branch
or --branch. The files of the project need not be on the machine.

--file <path>=<file> writes a file of the machine at a path of the project, created or replaced;
--move <old>=<new> renames one, --remove <path> deletes one; each can be repeated.

--regenerate-pom also brings pom.xml up to date in the same commit, as the Web IDE does: the
dependencies the routes and .camel.json need are added, and the file is made when there is none.
An empty project needs it to be built. What no route names is kept. A project without
.camel.json gets one, which declares what sends its metrics, its traces and its logs in JSON.

Needs:    rmia login; rmia set-bu or --business-unit; the project, from rmia project create.
Writes:   one commit on the branch of the project.
Prints:   one line per file, then the commit.
Again:    safe; with nothing changed, nothing is sent.
Next:     rmia project release <name> --next patch, for an integration to run exactly this version.`,
		Example: `  rmia project write orders -m "Add the CRM route" --file src/main/resources/crm.yaml=./crm.yaml --regenerate-pom
  rmia project write orders -m "Tidy up" --move notes.txt=docs/notes.txt --remove old.yaml`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if strings.TrimSpace(message) == "" {
				return errors.New("give the commit a message with -m")
			}
			changes := edit{}
			for _, given := range files {
				to, from, ok := strings.Cut(given, "=")
				if !ok || from == "" {
					return fmt.Errorf("--file %s: give <path in the project>=<file>", given)
				}
				p, err := projectPath(to)
				if err != nil {
					return err
				}
				data, err := os.ReadFile(from)
				if err != nil {
					return err
				}
				// An empty file is a content, not a removal.
				if err := changes.put(p, append([]byte{}, data...)); err != nil {
					return err
				}
			}
			for _, given := range removes {
				p, err := projectPath(given)
				if err != nil {
					return err
				}
				if err := changes.put(p, nil); err != nil {
					return err
				}
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			repo, at, err := branchOf(ctx, t, name, branch)
			if err != nil {
				return err
			}
			for _, given := range moves {
				old, now, ok := strings.Cut(given, "=")
				if !ok {
					return fmt.Errorf("--move %s: give <old path>=<new path>", given)
				}
				from, err := projectPath(old)
				if err != nil {
					return err
				}
				to, err := projectPath(now)
				if err != nil {
					return err
				}
				data, _, err := readRemote(ctx, t, name, at, from)
				if err != nil {
					return err
				}
				if err := errors.Join(changes.put(from, nil), changes.put(to, append([]byte{}, data...))); err != nil {
					return err
				}
			}
			if len(changes) == 0 && !regeneratePom {
				return errors.New("nothing to change: give --file, --move, --remove or --regenerate-pom")
			}
			if regeneratePom {
				if err := addPom(ctx, t, repo, name, at, changes); err != nil {
					return err
				}
			}
			return commitEdit(ctx, t, repo, name, at, message, changes, cmd)
		},
	}
	fl := cmd.Flags()
	fl.StringVarP(&message, "message", "m", "", "message of the commit")
	fl.StringVar(&branch, "branch", "", "branch to commit on (default: the default branch of the project)")
	fl.StringArrayVar(&files, "file", nil, "file to create or replace, as <path in the project>=<file>; repeat it for several")
	fl.StringArrayVar(&moves, "move", nil, "file to rename, as <old path>=<new path>; repeat it for several")
	fl.StringArrayVar(&removes, "remove", nil, "path of a file to delete from the project; repeat it for several")
	fl.BoolVar(&regeneratePom, "regenerate-pom", false, "add to pom.xml, made when there is none, the dependencies the routes need")
	requireFlags(cmd, "message")
	s.bindBusinessUnit(cmd)
	return cmd
}

// checkout writes the files of a project in a temporary folder, to be removed with done.
func checkout(ctx context.Context, t target, repo repository, name, ref string) (root string, done func(), err error) {
	parent, err := os.MkdirTemp("", "rmia-project-*")
	if err != nil {
		return "", func() {}, err
	}
	done = func() { os.RemoveAll(parent) }
	root = filepath.Join(parent, "files")
	if err := os.Mkdir(root, 0o700); err != nil || repo.Empty {
		return root, done, err
	}
	data, _, err := t.api.Download(ctx, t.path("/assets/v1/repositories/%s/%s/archive", t.businessUnit, name)+"?ref="+url.QueryEscape(ref), t.businessUnit)
	if err != nil {
		return root, done, err
	}
	_, err = project.Extract(data, root)
	return root, done, err
}

// addPom computes pom.xml from the project as the commit leaves it.
func addPom(ctx context.Context, t target, repo repository, name, ref string, changes edit) error {
	if _, given := changes[pom.File]; given {
		return fmt.Errorf("give %s or --regenerate-pom, not both", pom.File)
	}
	root, done, err := checkout(ctx, t, repo, name, ref)
	defer done()
	if err != nil {
		return err
	}
	return addPomFrom(root, t.businessUnit, name, changes)
}

// addPomFrom is addPom for a project whose files are already in root.
func addPomFrom(root, businessUnit, name string, changes edit) error {
	for p, content := range changes {
		file := filepath.Join(root, filepath.FromSlash(p))
		if content == nil {
			if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(file, content, 0o600); err != nil {
			return err
		}
	}
	res, err := pom.Regenerate(root, businessUnit, name, false)
	if errors.Is(err, pom.ErrOwnPom) {
		return fmt.Errorf("%w: write without --regenerate-pom", err)
	}
	if err != nil {
		return err
	}
	if res.Changed {
		changes[pom.File] = res.Content
	}
	if _, named := changes[pom.Manifest]; res.Manifest != nil && !named {
		changes[pom.Manifest] = res.Manifest
	}
	return nil
}

func commitEdit(ctx context.Context, t target, repo repository, name, branch, message string, changes edit, cmd *cobra.Command) error {
	var sent []project.Change
	paths := make([]string, 0, len(changes))
	for p := range changes {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		sha, found := "", false
		if !repo.Empty {
			var err error
			if sha, found, err = remoteFile(ctx, t, name, branch, p); err != nil {
				return err
			}
		}
		content := changes[p]
		switch {
		case content == nil && !found:
			return fmt.Errorf("no file %s in %s: rmia project files %s gives them", p, name, name)
		case content == nil:
			sent = append(sent, project.Change{Operation: project.Delete, Path: p, SHA: sha})
		case !found:
			sent = append(sent, project.Change{Operation: project.Create, Path: p})
		case sha != project.BlobSHA(content):
			sent = append(sent, project.Change{Operation: project.Update, Path: p, SHA: sha})
		}
	}
	w := cmd.OutOrStdout()
	if len(sent) == 0 {
		fmt.Fprintf(w, "Nothing to change: %s already holds this on %s\n", name, branch)
		return nil
	}
	return sendChanges(ctx, t, name, branch, message, sent, func(p string) ([]byte, error) { return changes[p], nil }, w)
}
