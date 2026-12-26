package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

// The wiki of a project is kept by the Managed Git Provider beside its repository, as the
// Documentation tab of the console shows it.

type wikiCommit struct {
	SHA    string `json:"sha"`
	Author struct {
		Name string `json:"name"`
		Date string `json:"date"`
	} `json:"author"`
	Message string `json:"message"`
}

// wikiEntry is a page as the Git provider gives it. SubURL is its name in an address.
type wikiEntry struct {
	Title      string      `json:"title"`
	SubURL     string      `json:"sub_url"`
	LastCommit *wikiCommit `json:"last_commit"`
	Content    string      `json:"content_base64"`
}

type wikiPage struct {
	Page     string  `json:"page"`
	Title    string  `json:"title"`
	Revision string  `json:"revision,omitempty"`
	Date     string  `json:"date,omitempty"`
	Author   string  `json:"author,omitempty"`
	Message  string  `json:"message,omitempty"`
	Content  *string `json:"content,omitempty"`
}

func (e wikiEntry) page() wikiPage {
	p := wikiPage{Page: e.SubURL, Title: e.Title}
	if e.LastCommit != nil {
		p.Revision, p.Date, p.Author, p.Message = e.LastCommit.SHA, e.LastCommit.Author.Date, e.LastCommit.Author.Name, strings.TrimSpace(e.LastCommit.Message)
	}
	return p
}

func newProjectWikiCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wiki",
		Short: "Read and change the pages of the wiki of a project",
		Long: `The wiki of a project holds its documentation, in Markdown pages kept beside its repository: the
code and its history are not touched by a change of the wiki. Only a project of the Managed Git
Provider has one.

A page is named by its title, or by its name in an address, as rmia project wiki list gives them.`,
		Example: `  rmia project wiki list orders
  rmia project wiki read orders Home
  rmia project wiki write orders "Error handling" --file errors.md -m "Describe the retries"`,
	}
	cmd.AddCommand(newProjectWikiListCommand(d), newProjectWikiReadCommand(d), newProjectWikiWriteCommand(d), newProjectWikiDeleteCommand(d))
	return cmd
}

// wikiPagesAtOnce is the most the Git provider gives in one answer.
const wikiPagesAtOnce = 50

// wikiPages gives every page of the wiki. The platform answers an absent project with no page:
// the project is looked for first.
func wikiPages(ctx context.Context, t target, project string) ([]wikiEntry, error) {
	source, err := readGitSource(ctx, t)
	if err != nil {
		return nil, err
	}
	if source != nil && source.Provider != "" && source.Provider != "DEFAULT" {
		return nil, fmt.Errorf("the projects of this business unit are kept in %s: the platform only has the wikis of its Managed Git Provider", source.Provider)
	}
	if _, _, err := branchOf(ctx, t, project, ""); err != nil {
		return nil, err
	}
	var pages []wikiEntry
	seen := map[string]bool{}
	for n := 1; ; n++ {
		var answer struct {
			Data []wikiEntry `json:"data"`
		}
		query := fmt.Sprintf("?page=%d&limit=%d", n, wikiPagesAtOnce)
		if err := t.call(ctx, http.MethodGet, t.path("/assets/v1/%s/repositories/%s/wiki/pages", t.businessUnit, project)+query, nil, &answer); err != nil {
			return nil, err
		}
		added := false
		for _, e := range answer.Data {
			if !seen[e.SubURL] {
				seen[e.SubURL], added = true, true
				pages = append(pages, e)
			}
		}
		if !added {
			return pages, nil
		}
	}
}

// findWikiPage looks for the name in an address first: two pages may have the same title.
func findWikiPage(pages []wikiEntry, name string) (wikiEntry, bool, error) {
	for _, e := range pages {
		if e.SubURL == name {
			return e, true, nil
		}
	}
	var found []wikiEntry
	for _, e := range pages {
		if e.Title == name {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return wikiEntry{}, false, nil
	case 1:
		return found[0], true, nil
	}
	return wikiEntry{}, false, fmt.Errorf("several pages have the title %s: name one by its page, as rmia project wiki list gives it", name)
}

func wikiPagePath(t target, project, page string) string {
	return t.path("/assets/v1/%s/repositories/%s/wiki/page/%s", t.businessUnit, project, page)
}

// readWikiPage gives a page with its content, or false when the wiki has no such page.
func readWikiPage(ctx context.Context, t target, project, name string) (wikiPage, bool, error) {
	pages, err := wikiPages(ctx, t, project)
	if err != nil {
		return wikiPage{}, false, err
	}
	entry, found, err := findWikiPage(pages, name)
	if err != nil || !found {
		return wikiPage{}, false, err
	}
	var answer struct {
		Data wikiEntry `json:"data"`
	}
	if err := t.call(ctx, http.MethodGet, wikiPagePath(t, project, entry.SubURL), nil, &answer); err != nil {
		return wikiPage{}, false, err
	}
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(answer.Data.Content, "\n", ""))
	if err != nil {
		return wikiPage{}, false, fmt.Errorf("the content of %s cannot be read: %w", name, err)
	}
	if answer.Data.LastCommit == nil {
		answer.Data.LastCommit = entry.LastCommit
	}
	p, content := answer.Data.page(), string(data)
	p.Page, p.Title, p.Content = entry.SubURL, entry.Title, &content
	return p, true, nil
}

func noWikiPage(project, name string) error {
	return fmt.Errorf("no page %s in the wiki of %s: rmia project wiki list %s gives them", name, project, project)
}

func newProjectWikiListCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var query string
	var page, size int
	cmd := &cobra.Command{
		Use:   "list <project>",
		Short: "List the pages of the wiki of a project",
		Long: `Lists the pages of the wiki of a project, by title: the name of the page in an address, its title,
its last change and the revision this change made. -q keeps the pages whose title or name holds
a text. A wiki without a page gives an empty list.

Needs:    rmia login; rmia set-bu or --business-unit; a project of the Managed Git Provider.
Writes:   nothing.
Prints:   one line per page, then the total.
Next:     rmia project wiki read <project> <page>.`,
		Example: `  rmia project wiki list orders
  rmia project wiki list orders -q error -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if page < 1 || size < 1 || size > 100 {
				return errors.New("--page starts at 1 and --page-size goes from 1 to 100")
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			entries, err := wikiPages(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			kept, text := []wikiPage{}, strings.ToLower(query)
			for _, e := range entries {
				if strings.Contains(strings.ToLower(e.Title), text) || strings.Contains(strings.ToLower(e.SubURL), text) {
					kept = append(kept, e.page())
				}
			}
			slices.SortFunc(kept, func(a, b wikiPage) int {
				return strings.Compare(strings.ToLower(a.Title)+"\x00"+a.Page, strings.ToLower(b.Title)+"\x00"+b.Page)
			})
			first := min((page-1)*size, len(kept))
			v := struct {
				Project string     `json:"project"`
				Total   int        `json:"total"`
				Page    int        `json:"page"`
				Pages   []wikiPage `json:"pages"`
			}{args[0], len(kept), page, kept[first:min(first+size, len(kept))]}
			w := cmd.OutOrStdout()
			return out.print(w, v, func() {
				if len(kept) == 0 {
					fmt.Fprintf(w, "No page in the wiki of %s\n", args[0])
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "PAGE\tTITLE\tUPDATED\tAUTHOR\tREVISION")
				for _, p := range v.Pages {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.10s\n", p.Page, p.Title, orDash(p.Date), orDash(p.Author), orDash(p.Revision))
				}
				tw.Flush()
				fmt.Fprintf(w, "%d pages in all\n", len(kept))
			})
		},
	}
	cmd.Flags().StringVarP(&query, "query", "q", "", "keep the pages whose title or name holds this text")
	pageFlags(cmd, &page, &size, 50)
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newProjectWikiReadCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "read <project> <page>",
		Short: "Print a page of the wiki of a project",
		Long: `Prints the Markdown of a page of the wiki as it is kept, without adding anything to it.

Needs:    rmia login; rmia set-bu or --business-unit; a project of the Managed Git Provider.
Writes:   nothing.
Prints:   the content of the page; with -o json, its title and its revision too.
Next:     change it, then rmia project wiki write <project> <page> --file <file>.`,
		Example: `  rmia project wiki read orders Home
  rmia project wiki read orders "Error handling" > errors.md
  rmia project wiki read orders Home -o json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			p, found, err := readWikiPage(cmd.Context(), t, args[0], args[1])
			if err != nil {
				return err
			}
			if !found {
				return noWikiPage(args[0], args[1])
			}
			w := cmd.OutOrStdout()
			return out.print(w, p, func() { fmt.Fprint(w, *p.Content) })
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newProjectWikiWriteCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var file, message, revision string
	cmd := &cobra.Command{
		Use:   "write <project> <page>",
		Short: "Create a page of the wiki of a project, or replace its content",
		Long: `Writes a Markdown file as a page of the wiki, whole: the page is created under this title when
the wiki has none, and its content is replaced otherwise. The first page starts the wiki.

--if-revision writes only when the page is still at this revision, given whole, as the JSON of
rmia project wiki read has it. It is compared just before the page is written: a change made at
that very moment is not seen.

Needs:    rmia login; rmia set-bu or --business-unit; a project of the Managed Git Provider.
Writes:   the page, in one commit of the wiki. The repository of the project is not changed.
Prints:   what was done, and the revision of the page.
Again:    safe; with the same content, nothing is sent.
Next:     rmia project wiki read <project> <page>.`,
		Example: `  rmia project wiki write orders "Error handling" --file errors.md -m "Describe the retries"
  rmia project wiki write orders Home --file home.md --if-revision 3f2a9c0d1e4b5a6978877665544332211ffeeddc`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, name := args[0], strings.TrimSpace(args[1])
			if name == "" {
				return errors.New("give the page a title")
			}
			content, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			if !utf8.Valid(content) {
				return fmt.Errorf("%s is not a text file in UTF-8", file)
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			now, found, err := readWikiPage(ctx, t, project, name)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("if-revision") {
				if !found {
					return fmt.Errorf("%s has no page %s at revision %s: nothing was written", project, name, revision)
				}
				if revision == "" || now.Revision != revision {
					return fmt.Errorf("the page %s was changed since: it is at revision %s and not at %q. Nothing was written: read it again", name, orDash(now.Revision), revision)
				}
			}
			v := struct {
				Project string `json:"project"`
				wikiPage
				Change string `json:"change"`
			}{project, now, "none"}
			v.Content = nil
			if !found || !bytes.Equal([]byte(*now.Content), content) {
				// Without a title, the Git provider renames the page to unnamed.
				body := map[string]any{"title": orElseText(now.Title, name), "content_base64": base64.StdEncoding.EncodeToString(content)}
				if message = strings.TrimSpace(message); message != "" {
					body["message"] = message
				}
				method, path := http.MethodPatch, wikiPagePath(t, project, now.Page)
				v.Change = "updated"
				if !found {
					method, path = http.MethodPost, t.path("/assets/v1/%s/repositories/%s/wiki/new", t.businessUnit, project)
					v.Change = "created"
				}
				var answer struct {
					Data wikiEntry `json:"data"`
				}
				if err := t.call(ctx, method, path, body, &answer); err != nil {
					return err
				}
				v.wikiPage = answer.Data.page()
				v.Page, v.Title = orElseText(v.Page, now.Page), orElseText(v.Title, orElseText(now.Title, name))
			}
			w := cmd.OutOrStdout()
			return out.print(w, v, func() {
				if v.Change == "none" {
					fmt.Fprintf(w, "Nothing to change: %s already has this content, at revision %s\n", v.Title, orDash(v.Revision))
					return
				}
				fmt.Fprintf(w, "Page %s %s in the wiki of %s, revision %s\n", v.Title, v.Change, project, orDash(v.Revision))
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&file, "file", "", "Markdown file with the whole content of the page, in UTF-8")
	fl.StringVarP(&message, "message", "m", "", "message kept with the change (default: the one of the Git provider)")
	fl.StringVar(&revision, "if-revision", "", "write only when the page is still at this revision")
	requireFlags(cmd, "file")
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}

func newProjectWikiDeleteCommand(d Deps) *cobra.Command {
	var s scope
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <project> <page>",
		Short: "Delete a page of the wiki of a project",
		Long: `Deletes one page of the wiki. The other pages and the repository of the project are not touched.
--yes confirms the deletion.

Needs:    rmia login; rmia set-bu or --business-unit; a project of the Managed Git Provider.
Writes:   removes the page.
Prints:   that the page is deleted.
Again:    a page already deleted is not found.`,
		Example: `  rmia project wiki delete orders "Old notes" --yes`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return fmt.Errorf("the page %s of the wiki of %s would be deleted. Add --yes to delete it", args[1], args[0])
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			pages, err := wikiPages(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			entry, found, err := findWikiPage(pages, args[1])
			if err != nil {
				return err
			}
			if !found {
				return noWikiPage(args[0], args[1])
			}
			if err := t.call(cmd.Context(), http.MethodDelete, wikiPagePath(t, args[0], entry.SubURL), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Page %s deleted from the wiki of %s\n", entry.Title, args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the deletion")
	s.bindBusinessUnit(cmd)
	return cmd
}
