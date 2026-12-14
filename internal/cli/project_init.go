package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

func newProjectInitCommand(d Deps) *cobra.Command {
	var s scope
	var dir, description string
	cmd := &cobra.Command{
		Use:   "init [<name>]",
		Short: "Create a project from Blank Routes and write its files in the current folder",
		Long: `Creates a private project from Blank Routes, as the blank card of the console does, and writes
its files in the current folder, or in --dir. It is rmia project create without --template, in
the folder you are in. The name is that of the folder unless given; it is lowercased, starts
with a letter or a digit, then letters, digits, dashes, dots and underscores, 100 characters at
most. The folder must be empty: nothing on disk is overwritten.

Needs:    rmia login; rmia set-bu or --business-unit; an empty folder.
Writes:   the project in the Git source; its files in the folder.
Prints:   the project, then the folder its files are in.
Again:    refused: the name is taken, or the folder now holds the files.
Next:     change the files, then rmia project push.`,
		Example: `  rmia project init
  rmia project init orders --description "Orders from Kafka to the ERP"
  rmia project init billing --dir ./billing-routes`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var name string
			if len(args) == 1 {
				name = args[0]
			} else {
				abs, err := filepath.Abs(dir)
				if err != nil {
					return err
				}
				if name, err = checkProjectName(filepath.Base(abs)); err != nil {
					return fmt.Errorf("the folder %s does not make a project name: %v. Give one: rmia project init <name>", filepath.Base(abs), err)
				}
			}
			if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
				return fmt.Errorf("%s holds files: give an empty folder with --dir, or create the project only with rmia project create %s --no-fetch", dir, name)
			}
			create := newProjectCreateCommand(d)
			create.SetContext(cmd.Context())
			create.SetOut(cmd.OutOrStdout())
			create.SetErr(cmd.ErrOrStderr())
			fl := create.Flags()
			_ = fl.Set("dir", dir)
			if description != "" {
				_ = fl.Set("description", description)
			}
			if s.businessUnit != "" {
				_ = fl.Set("business-unit", s.businessUnit)
			}
			return create.RunE(create, []string{name})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "folder to write the files in, absent or empty")
	cmd.Flags().StringVar(&description, "description", "", "description of the project")
	s.bindBusinessUnit(cmd)
	return cmd
}
