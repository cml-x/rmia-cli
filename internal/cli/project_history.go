package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
	"github.com/spf13/cobra"
)

type projectCommit struct {
	Commit  string   `json:"commit"`
	Date    string   `json:"date"`
	Author  string   `json:"author"`
	Message string   `json:"message"`
	Files   []string `json:"files,omitempty"`
}

func newProjectHistoryCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var ref, file string
	var page, size int
	cmd := &cobra.Command{
		Use:   "history <name>",
		Short: "List the last commits of a project",
		Long: `Lists the commits of a project, the latest first, on its default branch or at --ref: when, who,
the message and, with the Managed Git Provider and Gitea, the files changed. With --path, only
those that changed a file.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one line per commit; with -o json, the messages whole.
Next:     rmia project diff <name> <commit>, for what changed since a commit.`,
		Example: `  rmia project history orders
  rmia project history orders --path src/main/resources/routes/orders.camel.yaml`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if page < 1 || size < 1 || size > 50 {
				return errors.New("--page starts at 1 and --page-size goes from 1 to 50")
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			repo, at, err := branchOf(cmd.Context(), t, args[0], ref)
			if err != nil {
				return err
			}
			query := url.Values{"branch": {at}, "limit": {fmt.Sprint(size)}, "page": {fmt.Sprint(page)}}
			if file != "" {
				if file, err = projectPath(file); err != nil {
					return err
				}
				query.Set("path", file)
			}
			var answer struct {
				Data []struct {
					SHA    string `json:"sha"`
					Commit struct {
						Message string `json:"message"`
						Author  struct {
							Name string `json:"name"`
							Date string `json:"date"`
						} `json:"author"`
					} `json:"commit"`
					Files []struct {
						Filename string `json:"filename"`
					} `json:"files"`
				} `json:"data"`
			}
			if !repo.Empty {
				err := t.call(cmd.Context(), http.MethodGet, t.path("/assets/v1/%s/repositories/%s/commits", t.businessUnit, args[0])+"?"+query.Encode(), nil, &answer)
				if err != nil {
					return notAt(err, args[0], at)
				}
			}
			v := struct {
				Project string          `json:"project"`
				Ref     string          `json:"ref"`
				Page    int             `json:"page"`
				Commits []projectCommit `json:"commits"`
			}{args[0], at, page, []projectCommit{}}
			for _, c := range answer.Data {
				commit := projectCommit{Commit: c.SHA, Date: c.Commit.Author.Date, Author: c.Commit.Author.Name, Message: strings.TrimSpace(c.Commit.Message)}
				for _, f := range c.Files {
					commit.Files = append(commit.Files, f.Filename)
				}
				v.Commits = append(v.Commits, commit)
			}
			w := cmd.OutOrStdout()
			return out.print(w, v, func() {
				if len(v.Commits) == 0 {
					fmt.Fprintf(w, "No commit of %s at %s here\n", args[0], at)
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "COMMIT\tDATE\tAUTHOR\tFILES\tMESSAGE")
				for _, c := range v.Commits {
					files := "-"
					if len(c.Files) > 0 {
						files = fmt.Sprint(len(c.Files))
					}
					first, _, _ := strings.Cut(c.Message, "\n")
					fmt.Fprintf(tw, "%.10s\t%s\t%s\t%s\t%s\n", c.Commit, c.Date, orDash(c.Author), files, first)
				}
				tw.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "", "branch, tag or commit to start from (default: the default branch)")
	cmd.Flags().StringVar(&file, "path", "", "keep the commits that changed this file or this folder")
	cmd.Flags().IntVar(&page, "page", 1, "page, from 1")
	cmd.Flags().IntVar(&size, "page-size", 20, "commits per page, 50 at most")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

// mostDiff is how much text of the changes an answer holds.
const mostDiff = 40 << 10

type fileDiff struct {
	Path    string `json:"path"`
	Change  string `json:"change"`
	Added   int    `json:"linesAdded"`
	Removed int    `json:"linesRemoved"`
	Diff    string `json:"diff,omitempty"`
	Note    string `json:"note,omitempty"`
}

func newProjectDiffCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var only string
	var summary bool
	cmd := &cobra.Command{
		Use:   "diff <name> <from> [<to>]",
		Short: "Show what changed in a project between two branches, tags or commits",
		Long: fmt.Sprintf(`Compares the files of a project at two branches, tags or commits: those added, removed and changed,
with their lines. Without <to>, compares with the default branch: what a next release would bring.
A file renamed is shown removed, then added. The lines are given up to %d KB in all, the other
files are then listed without them: --path gives those of one.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   the changes, as git diff does.
Next:     rmia project release <name>.`, mostDiff>>10),
		Example: `  rmia project diff orders v1.2.0
  rmia project diff orders v1.1.0 v1.2.0 --summary
  rmia project diff orders v1.2.0 --path src/main/resources/routes`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if only != "" {
				var err error
				if only, err = projectPath(only); err != nil {
					return err
				}
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			asked := ""
			if len(args) == 3 {
				asked = args[2]
			}
			repo, to, err := branchOf(cmd.Context(), t, args[0], asked)
			if err != nil {
				return err
			}
			var sides [2]map[string][]byte
			for i, ref := range []string{args[1], to} {
				if sides[i], err = filesAt(cmd.Context(), t, repo, args[0], ref, only); err != nil {
					return err
				}
			}
			v := struct {
				Project string     `json:"project"`
				From    string     `json:"from"`
				To      string     `json:"to"`
				Files   []fileDiff `json:"files"`
			}{args[0], args[1], to, differences(sides[0], sides[1], summary)}
			w := cmd.OutOrStdout()
			return out.print(w, v, func() {
				if len(v.Files) == 0 {
					fmt.Fprintf(w, "Nothing changed in %s between %s and %s\n", args[0], args[1], to)
					return
				}
				for _, f := range v.Files {
					fmt.Fprintf(w, "%s %s  +%d -%d\n", f.Change, f.Path, f.Added, f.Removed)
					if f.Note != "" {
						fmt.Fprintf(w, "  %s\n", f.Note)
					}
					fmt.Fprint(w, f.Diff)
				}
			})
		},
	}
	cmd.Flags().StringVar(&only, "path", "", "compare this file or this folder only")
	cmd.Flags().BoolVar(&summary, "summary", false, "list the files with the number of their lines changed, without the lines")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

// filesAt reads the files of a project at a ref; only keeps one of them, or a folder.
func filesAt(ctx context.Context, t target, repo repository, name, ref, only string) (map[string][]byte, error) {
	root, done, err := checkout(ctx, t, repo, name, ref)
	defer done()
	if err != nil {
		return nil, notAt(err, name, ref)
	}
	files := map[string][]byte{}
	err = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if only == "" || rel == only || strings.HasPrefix(rel, only+"/") {
			files[rel], err = os.ReadFile(p)
		}
		return err
	})
	return files, err
}

func differences(from, to map[string][]byte, summary bool) []fileDiff {
	var names []string
	for name := range from {
		names = append(names, name)
	}
	for name := range to {
		if _, both := from[name]; !both {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	changed, size := []fileDiff{}, 0
	for _, name := range names {
		before, had := from[name]
		after, has := to[name]
		if had && has && bytes.Equal(before, after) {
			continue
		}
		f := fileDiff{Path: name, Change: "changed"}
		switch {
		case !had:
			f.Change = "added"
		case !has:
			f.Change = "removed"
		}
		if !utf8.Valid(before) || !utf8.Valid(after) {
			f.Note = "Not a text file"
			changed = append(changed, f)
			continue
		}
		text, _ := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: linesOf(before), B: linesOf(after), Context: 3})
		for _, line := range strings.Split(text, "\n") {
			switch {
			case strings.HasPrefix(line, "+"):
				f.Added++
			case strings.HasPrefix(line, "-"):
				f.Removed++
			}
		}
		switch {
		case summary:
		case size+len(text) > mostDiff:
			f.Note = "Its lines are left out, the answer would be too long: compare this file only"
			if len(names) == 1 {
				f.Diff, f.Note = cut(text, mostDiff), "Its lines are cut: the change is too long to be given whole"
			}
		default:
			f.Diff = text
			size += len(text)
		}
		changed = append(changed, f)
	}
	return changed
}

func linesOf(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	lines := strings.SplitAfter(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	if last := len(lines) - 1; lines[last] == "" {
		return lines[:last]
	} else {
		lines[last] += "\n"
	}
	return lines
}
