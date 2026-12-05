// Package main implements the pg-resilience command-line tool.
//
// pg-resilience is the first tool in the plumb toolbox. It answers one
// question about a PostgreSQL cluster under a specified failure: how much
// acknowledged data could be lost, and how long could writes be down?
package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// Build-time metadata. These are injected at release time via -ldflags
// (e.g. -X main.version=1.2.3) and fall back to development values.
var (
	version = "0.0.0-dev"
	commit  = "dev"
	date    = "unknown"
)

// newRootCmd builds the pg-resilience root command. It is a factory rather
// than a package-level variable so that tests can construct isolated
// instances and inspect or execute them independently.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "pg-resilience",
		Short: "Check PostgreSQL failure resilience: data loss and write downtime under a specified failure.",
		Long: `pg-resilience is part of plumb, a toolbox that turns claims about a
PostgreSQL cluster into evidence-backed verdicts.

It answers one question about a cluster under a specified failure:
how much acknowledged data could we lose, and how long could writes be
down? In other words, it checks a cluster's data-loss (RPO) and
write-recovery (RTO) targets against its real topology, configuration,
and measured or drilled evidence.

This build is the M0 foundation: the Go module, the Cobra CLI skeleton,
and the shared plumb conventions (report envelope, exit codes, credential
handling) are in place. The commands that act on a policy — validate,
schema, and check — arrive in M1.`,
		Version: version,
	}
	root.AddCommand(newVersionCmd())
	return root
}

// newVersionCmd returns the `version` subcommand, which prints the full build
// metadata (version, commit, date) so an operator can identify exactly which
// build they are running. The --version flag on the root command still shows
// the version alone; this is the detailed form.
func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version and build information.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(),
				"pg-resilience\n  version: %s\n  commit:  %s\n  date:    %s\n",
				version, commit, date)
			return err
		},
	}
}

// Execute runs the root command and returns any error it produced. It does
// not call os.Exit so that callers (main, tests) control the process exit.
func Execute() error {
	return newRootCmd().Execute()
}
