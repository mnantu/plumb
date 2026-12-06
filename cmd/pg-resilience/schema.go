package main

import (
	"github.com/spf13/cobra"

	"github.com/mnantu/plumb/internal/config"
)

// newSchemaCmd returns the `schema` subcommand, which prints the JSON Schema
// for a ResiliencePolicy (docs/conventions.md §1).
func newSchemaCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema for a ResiliencePolicy.",
		Long: `Print the JSON Schema for a ResiliencePolicy document.

The schema is the machine-readable definition of the policy format:
editors can use it for autocompletion and diagnostics. It is printed as
pretty JSON on stdout.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			if _, err := out.Write(config.SchemaJSON()); err != nil {
				return &exitError{code: 4, message: "cannot write schema: " + err.Error()}
			}
			if _, err := out.Write([]byte{'\n'}); err != nil {
				return &exitError{code: 4, message: "cannot write schema: " + err.Error()}
			}
			return nil
		},
	}
}
