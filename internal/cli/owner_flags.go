package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

// ownerFlags choose who a cluster belongs to: a business unit, or a whole organization. Without
// either, the business unit of rmia set-bu.
type ownerFlags struct {
	org, businessUnit string
}

func (f *ownerFlags) bind(cmd *cobra.Command, what string) {
	cmd.Flags().StringVar(&f.org, "org", "", "organization id: "+what+" every business unit of it")
	cmd.Flags().StringVar(&f.businessUnit, "business-unit", "", "business unit id: "+what+" this business unit (default the one of rmia set-bu)")
	cmd.MarkFlagsMutuallyExclusive("org", "business-unit")
}

// resolve gives the organization or the business unit to act in, the flags first.
func (f *ownerFlags) resolve(store ContextStore) (org, businessUnit string, err error) {
	if f.org != "" || f.businessUnit != "" {
		return f.org, f.businessUnit, nil
	}
	c, err := store.Load()
	if err != nil {
		return "", "", err
	}
	if c.BusinessUnit != nil && c.BusinessUnit.ID != "" {
		return "", c.BusinessUnit.ID, nil
	}
	return "", "", errors.New("no business unit chosen: run rmia set-bu <business unit>, give --business-unit, or --org for the whole organization")
}
