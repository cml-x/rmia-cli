package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/project"
	"github.com/spf13/cobra"
)

type contentEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	SHA  string `json:"sha"`
	Type string `json:"type"`
}

func newProjectPushCommand(d Deps) *cobra.Command {
	var s scope
	var message, name, branch string
	var files []string
	var withDeletes, dryRun bool
	cmd := &cobra.Command{
		Use:   "push [<folder>]",
		Short: "Send the changes of a folder to its project, in one commit",
		Long: `Compares the files of a folder, . by default, with a branch of its project, the default branch
or --branch, and sends what differs in one commit with the message of -m: a new file is created,
a changed file updated. The project is the one named as the folder, or --project. The folder .git
and the paths matched by the lines of a .rmiaignore file at the top of the folder are left out:
one pattern per line, such as *.log, # for a comment, a trailing / for a folder.

A file of the project that is not in the folder stays and is listed; --delete removes it. --file
sends only the files named, relative to the folder; a named file absent from the folder needs
--delete, which removes it from the project. --dry-run lists the changes and sends nothing.

Needs:    rmia login; rmia set-bu or --business-unit; the project, from rmia project create or fetch.
Writes:   one commit on the branch of the project; nothing on disk.
Prints:   one line per file sent, then the commit; with --dry-run, the changes only.
Again:    safe; with nothing changed, nothing is sent. Refused when the project changed on the
          platform since the files were fetched: fetch it in another folder, carry the changes over.`,
		Example: `  rmia project push -m "Read the orders from Kafka"
  rmia project push ./orders -m "Add the HTTP route" --dry-run
  rmia project push ./billing-routes --project billing -m "Drop the old route" --delete
  rmia project push -m "Fix the topic" --file src/main/resources/routes.yaml`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			folder := "."
			if len(args) == 1 {
				folder = args[0]
			}
			root, err := filepath.Abs(folder)
			if err != nil {
				return err
			}
			if info, err := os.Stat(root); err != nil || !info.IsDir() {
				return fmt.Errorf("%s is not a folder", folder)
			}
			if strings.TrimSpace(message) == "" {
				return errors.New("give the commit a message with -m")
			}
			proj, err := checkProjectName(orElseText(name, filepath.Base(root)))
			if err != nil {
				return fmt.Errorf("%v; give the project with --project", err)
			}
			ig, err := project.ReadIgnore(root)
			if err != nil {
				return err
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			repo, err := readRepository(ctx, t, proj)
			var apiErr *platform.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return fmt.Errorf("no project %s in the business unit: give its name with --project, or create it with rmia project create %s", proj, proj)
			}
			if err != nil {
				return err
			}
			if branch == "" {
				branch = orElseText(repo.DefaultBranch, "main")
			}
			var changes []project.Change
			var left []string
			if len(files) > 0 {
				changes, err = namedChanges(ctx, t, proj, branch, root, ig, files, withDeletes)
			} else {
				changes, left, err = folderChanges(ctx, t, proj, branch, root, ig, repo.Empty, withDeletes)
			}
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			defer printLeft(w, left)
			if len(changes) == 0 {
				fmt.Fprintf(w, "Nothing to push: %s is the same as %s\n", proj, branch)
				return nil
			}
			if dryRun {
				tw := table(w)
				fmt.Fprintln(tw, "OPERATION\tPATH")
				for _, c := range changes {
					fmt.Fprintf(tw, "%s\t%s\n", c.Operation, c.Path)
				}
				tw.Flush()
				fmt.Fprintf(w, "Dry run: nothing sent to %s\n", proj)
				return nil
			}
			return commitChanges(ctx, t, proj, branch, message, root, changes, w)
		},
	}
	fl := cmd.Flags()
	fl.StringVarP(&message, "message", "m", "", "message of the commit")
	fl.StringVar(&name, "project", "", "project to push to (default: the name of the folder)")
	fl.StringVar(&branch, "branch", "", "branch to commit on (default: the default branch of the project)")
	fl.StringArrayVar(&files, "file", nil, "send only this file, relative to the folder; repeat it for several")
	fl.BoolVar(&withDeletes, "delete", false, "remove from the project the files absent from the folder")
	fl.BoolVar(&dryRun, "dry-run", false, "list the changes without sending them")
	requireFlags(cmd, "message")
	s.bindBusinessUnit(cmd)
	return cmd
}

func printLeft(w io.Writer, left []string) {
	if len(left) == 0 {
		return
	}
	fmt.Fprintf(w, "Left on the platform, not in the folder (--delete removes them): %s\n", strings.Join(left, ", "))
}

func contentsPath(t target, repo, filePath, branch string) string {
	p := t.path("/assets/v1/%s/repositories/%s/contents", t.businessUnit, repo)
	if filePath != "" {
		p += "/" + url.PathEscape(filePath)
	}
	return p + "?ref=" + url.QueryEscape(branch)
}

// remoteTree reads the files of the branch, one call per folder.
func remoteTree(ctx context.Context, t target, repo, branch string, ig project.Ignore) (map[string]string, error) {
	files := map[string]string{}
	var walk func(dir string) error
	walk = func(dir string) error {
		var answer struct {
			Data []contentEntry `json:"data"`
		}
		if err := t.call(ctx, http.MethodGet, contentsPath(t, repo, dir, branch), nil, &answer); err != nil {
			return err
		}
		for _, e := range answer.Data {
			p := orElseText(e.Path, path.Join(dir, e.Name))
			switch {
			case ig.Excludes(p, e.Type == "dir"):
			case e.Type == "dir":
				if err := walk(p); err != nil {
					return err
				}
			case e.Type == "file":
				files[p] = e.SHA
			}
		}
		return nil
	}
	err := walk("")
	var apiErr *platform.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound && len(files) == 0 {
		return files, nil
	}
	return files, err
}

func folderChanges(ctx context.Context, t target, repo, branch, root string, ig project.Ignore, empty, withDeletes bool) ([]project.Change, []string, error) {
	local, err := project.LocalFiles(root, ig)
	if err != nil {
		return nil, nil, err
	}
	remote := map[string]string{}
	if !empty {
		if remote, err = remoteTree(ctx, t, repo, branch, ig); err != nil {
			return nil, nil, err
		}
	}
	changes, left := project.Compare(local, remote, withDeletes)
	return changes, left, nil
}

func namedChanges(ctx context.Context, t target, repo, branch, root string, ig project.Ignore, named []string, withDeletes bool) ([]project.Change, error) {
	local, remote := map[string]string{}, map[string]string{}
	for _, given := range named {
		rel, err := relativePath(root, given)
		if err != nil {
			return nil, err
		}
		if ig.Excludes(rel, false) {
			return nil, fmt.Errorf("%s is left out by %s or is under .git", rel, project.IgnoreFile)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		switch {
		case err == nil:
			local[rel] = project.BlobSHA(data)
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("%s cannot be read: %w", rel, err)
		}
		sha, found, err := remoteFile(ctx, t, repo, branch, rel)
		if err != nil {
			return nil, err
		}
		if found {
			remote[rel] = sha
		}
		_, here := local[rel]
		switch {
		case !here && !found:
			return nil, fmt.Errorf("%s is neither in the folder nor in the project", rel)
		case !here && !withDeletes:
			return nil, fmt.Errorf("%s is not in the folder: add --delete to remove it from the project", rel)
		}
	}
	changes, _ := project.Compare(local, remote, withDeletes)
	return changes, nil
}

func relativePath(root, given string) (string, error) {
	p := filepath.FromSlash(given)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("--file %s: give a file of the folder", given)
	}
	return filepath.ToSlash(rel), nil
}

func remoteFile(ctx context.Context, t target, repo, branch, rel string) (string, bool, error) {
	var answer struct {
		Data json.RawMessage `json:"data"`
	}
	err := t.call(ctx, http.MethodGet, contentsPath(t, repo, rel, branch), nil, &answer)
	var apiErr *platform.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if strings.HasPrefix(strings.TrimSpace(string(answer.Data)), "[") {
		return "", false, fmt.Errorf("%s is a folder in the project: name its files", rel)
	}
	var file contentEntry
	if err := json.Unmarshal(answer.Data, &file); err != nil || file.SHA == "" {
		return "", false, fmt.Errorf("the platform did not give the sha of %s", rel)
	}
	return file.SHA, true, nil
}

var remoteChanged = regexp.MustCompile(`(?i)\bsha\b|changed|does not match|conflict`)

func commitChanges(ctx context.Context, t target, repo, branch, message, root string, changes []project.Change, w io.Writer) error {
	files := make([]map[string]string, len(changes))
	for i, c := range changes {
		file := map[string]string{"path": c.Path, "operation": c.Operation}
		if c.SHA != "" {
			file["sha"] = c.SHA
		}
		if c.Operation != project.Delete {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.Path)))
			if err != nil {
				return err
			}
			file["content"] = base64.StdEncoding.EncodeToString(data)
		}
		files[i] = file
	}
	var answer struct {
		Data struct {
			Commit struct {
				SHA string `json:"sha"`
			} `json:"commit"`
		} `json:"data"`
	}
	body := map[string]any{"branch": branch, "message": message, "files": files}
	err := t.call(ctx, http.MethodPost, t.path("/assets/v1/%s/repositories/%s/contents", t.businessUnit, repo), body, &answer)
	var apiErr *platform.APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusConflict || remoteChanged.MatchString(apiErr.Message)) {
		return fmt.Errorf("%s changed on the platform since its files were fetched (%s): fetch it in another folder with rmia project fetch %s --dir <folder>, carry your changes over, then push again", repo, apiErr.Message, repo)
	}
	if err != nil {
		return err
	}
	done := map[string]string{project.Create: "created", project.Update: "updated", project.Delete: "deleted"}
	for _, c := range changes {
		fmt.Fprintf(w, "%-8s %s\n", done[c.Operation], c.Path)
	}
	if answer.Data.Commit.SHA != "" {
		fmt.Fprintf(w, "Pushed %d files to %s on %s, commit %s\n", len(changes), repo, branch, answer.Data.Commit.SHA)
	} else {
		fmt.Fprintf(w, "Pushed %d files to %s on %s\n", len(changes), repo, branch)
	}
	return nil
}
