package cli

import "github.com/spf13/cobra"

// LocalTenant exposes localTenant to the external tests.
var LocalTenant = func(cmd *cobra.Command) (string, error) { return localTenant(cmd) }
