package cli

import "github.com/spf13/cobra"

// ownerFlags choose who a cluster belongs to: a business unit, or a whole organization. One of
// the two is required, never both.
type ownerFlags struct {
	org, businessUnit string
}

func (f *ownerFlags) bind(cmd *cobra.Command, what string) {
	cmd.Flags().StringVar(&f.org, "org", "", "organization id: "+what+" every business unit of it")
	cmd.Flags().StringVar(&f.businessUnit, "business-unit", "", "business unit id: "+what+" this business unit")
	cmd.MarkFlagsOneRequired("org", "business-unit")
	cmd.MarkFlagsMutuallyExclusive("org", "business-unit")
}
