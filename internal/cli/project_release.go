package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/cml-x/rmia-cli/internal/platform"
	"github.com/cml-x/rmia-cli/internal/project"
	"github.com/spf13/cobra"
)

type release struct {
	ID          any    `json:"id"`
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	HTMLURL     string `json:"html_url,omitempty"`
	PublishedAt string `json:"published_at"`
	CreatedAt   string `json:"created_at"`
	Author      struct {
		Login string `json:"login"`
	} `json:"author"`
}

func listReleases(ctx context.Context, t target, repo string) ([]release, error) {
	var answer struct {
		Data []release `json:"data"`
	}
	err := t.call(ctx, http.MethodGet, t.path("/assets/v1/%s/repositories/%s/releases", t.businessUnit, repo)+"?limit=100", nil, &answer)
	return answer.Data, releaseError(err, repo, "", "list releases of")
}

// releaseError words the refusals as the Releases page of the console does.
func releaseError(err error, repo, tag, action string) error {
	var apiErr *platform.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch apiErr.Status {
	case http.StatusConflict:
		return fmt.Errorf("a release with tag %s already exists", tag)
	case http.StatusNotFound:
		return fmt.Errorf("project %s not found in the business unit", repo)
	case http.StatusForbidden:
		return fmt.Errorf("you don't have the permission to %s %s", action, repo)
	case http.StatusUnprocessableEntity:
		return fmt.Errorf("invalid release: %s", orElseText(apiErr.Message, "check the tag name and the branch"))
	}
	return err
}

func pickNext(s project.ReleaseSuggestions, next string) (string, error) {
	switch next {
	case "patch":
		return s.Patch, nil
	case "minor":
		return s.Minor, nil
	case "major":
		return s.Major, nil
	}
	return "", errors.New("--next is patch, minor or major")
}

func newProjectReleaseCommand(d Deps) *cobra.Command {
	var s scope
	var tag, next, notes, notesFile, ref string
	cmd := &cobra.Command{
		Use:   "release <project>",
		Short: "Publish a release of a project on a tag",
		Long: `Publishes a release of a project, as the integration editor does: a tag, the release named
after it and its notes. A release is a fixed version of the source: what is built from it is
always the same. The tag is created on the default branch when it does not exist, or on --ref.

Give the tag with --tag, or let --next compute it as the editor suggests it from the releases
already published: v1.0.0 first, then the next patch, minor or major of the highest version; a
version still in preparation (v1.3.0-rc.1) is finished (v1.3.0) by --next patch. Without --tag
nor --next, nothing is published and the suggestion is printed.

Needs:    rmia login; rmia set-bu or --business-unit; the project, with its changes pushed.
Writes:   the release, and its tag when the tag does not exist.
Prints:   the release published.
Again:    refused: the tag already has a release.
Next:     rmia project releases <project>.`,
		Example: `  rmia project release orders --next patch --notes "Read the orders from Kafka"
  rmia project release orders --tag v2.0.0 --notes-file CHANGES.md
  rmia project release orders --tag v1.4.0-rc.1 --ref release/1.4`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := args[0]
			if tag != "" && next != "" {
				return errors.New("give --tag or --next, not both")
			}
			if notes != "" && notesFile != "" {
				return errors.New("give --notes or --notes-file, not both")
			}
			if notesFile != "" {
				data, err := os.ReadFile(notesFile)
				if err != nil {
					return err
				}
				notes = string(data)
			}
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if tag == "" {
				releases, err := listReleases(ctx, t, repo)
				if err != nil {
					return err
				}
				tags := make([]string, len(releases))
				for i, r := range releases {
					tags[i] = r.TagName
				}
				suggested := project.SuggestRelease(tags)
				if next == "" {
					return fmt.Errorf("give the tag of the release with --tag; the editor suggests %s (--next patch), or %s (--next minor), %s (--next major)",
						suggested.Recommended, suggested.Minor, suggested.Major)
				}
				if tag, err = pickNext(suggested, next); err != nil {
					return err
				}
			}
			body := map[string]any{"tag_name": tag, "name": tag, "body": notes}
			if ref != "" {
				body["target_commitish"] = ref
			}
			var answer struct {
				Data release `json:"data"`
			}
			err = t.call(ctx, http.MethodPost, t.path("/assets/v1/%s/repositories/%s/releases", t.businessUnit, repo), body, &answer)
			if err := releaseError(err, repo, tag, "create releases on"); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Release %s of %s published\n", orElseText(answer.Data.TagName, tag), repo)
			if answer.Data.HTMLURL != "" {
				fmt.Fprintln(w, answer.Data.HTMLURL)
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&tag, "tag", "", "tag of the release, such as v1.2.0")
	fl.StringVar(&next, "next", "", "patch, minor or major: the tag after the highest release, as the editor suggests it")
	fl.StringVar(&notes, "notes", "", "notes of the release, in Markdown")
	fl.StringVar(&notesFile, "notes-file", "", "file holding the notes of the release, in Markdown")
	fl.StringVar(&ref, "ref", "", "branch or commit the tag is created on when it does not exist (default: the default branch)")
	s.bindBusinessUnit(cmd)
	return cmd
}

func newProjectReleasesCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "releases <project>",
		Short: "List the releases of a project",
		Long: `Lists the releases of a project, most recent first, up to 100: tag, name, whether it is a
draft or a pre-release, who published it and when.

Needs:    rmia login; rmia set-bu or --business-unit.
Writes:   nothing.
Prints:   one line per release; with -o json, the releases as the platform gives them.`,
		Example: `  rmia project releases orders
  rmia project releases orders -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inUnit(d)
			if err != nil {
				return err
			}
			releases, err := listReleases(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, releases, func() {
				if len(releases) == 0 {
					fmt.Fprintf(w, "No release yet. Publish one with: rmia project release %s --next patch\n", args[0])
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "TAG\tNAME\tDRAFT/PRE\tAUTHOR\tPUBLISHED")
				for _, r := range releases {
					state := ""
					switch {
					case r.Draft && r.Prerelease:
						state = "draft, pre-release"
					case r.Draft:
						state = "draft"
					case r.Prerelease:
						state = "pre-release"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.TagName, orDash(r.Name), orDash(state), orDash(r.Author.Login), orDash(orElseText(r.PublishedAt, r.CreatedAt)))
				}
				tw.Flush()
			})
		},
	}
	s.bindBusinessUnit(cmd)
	out.bind(cmd)
	return cmd
}
