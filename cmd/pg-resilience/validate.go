package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mnantu/plumb/internal/config"
)

// newValidateCmd returns the `validate` subcommand: it checks that a policy
// file is a valid ResiliencePolicy without evaluating it (exit 0 valid,
// 3 invalid, 4 unreadable).
func newValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate <policy-file>",
		Short: "Check that a policy file is a valid ResiliencePolicy.",
		Long: `Validate a ResiliencePolicy file.

The file is parsed and checked at every layer that does not require a live
cluster: YAML shape, JSON Schema conformance, cross-field constraints, and
credential hygiene. Nothing is evaluated; use check for verdicts.

Exit codes: 0 valid, 3 invalid policy, 4 could not be read.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := readPolicyFile(args)
			if err != nil {
				return err
			}
			if _, _, err := parsePolicy(cmd, data); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "policy OK: %s (%s %s)\n",
				args[0], config.APIVersion, config.Kind)
			return nil
		},
	}
}
