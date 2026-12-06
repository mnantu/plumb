package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/mnantu/plumb/internal/config"
	"github.com/mnantu/plumb/internal/report"
	"github.com/mnantu/plumb/internal/resilience"
	"github.com/mnantu/plumb/internal/resilience/evaluate"
)

// newCheckCmd returns the `check` subcommand: it evaluates the declared
// topology of a policy against its RPO/RTO objectives and renders the
// report (text by default).
func newCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check <policy-file>",
		Short: "Evaluate a declared topology against RPO and RTO objectives.",
		Long: `Check a ResiliencePolicy against its declared topology.

M1 is offline: verdicts come from the static rule catalog (redundancy,
replication, failover, re-route) applied to the topology the policy
declares. A verdict is pass or fail only where configuration and invariants
prove it; everything a lag series (M2) or a failover drill (M3) would
supply is reported as unknown.

The report goes to stdout in the requested --format (text by default; use
json for the machine contract). The exit code is the verdict summary:
0 all pass, 1 at least one objective failed, 2 unknowns only (honoring
report.unknown_is), 3 invalid policy, 4 runtime error.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := readPolicyFile(args)
			if err != nil {
				return err
			}
			p, _, err := parsePolicy(cmd, data)
			if err != nil {
				return err
			}
			top, err := resilience.FromPolicy(p)
			if err != nil {
				return &exitError{code: 4, message: fmt.Sprintf("build topology: %v", err)}
			}
			rep, err := evaluate.Evaluate(cmd.Context(), p, &top)
			if err != nil {
				return &exitError{code: 4, message: fmt.Sprintf("evaluate: %v", err)}
			}
			env := report.Build(p.Metadata.Name, config.APIVersion, rep, time.Now())
			out, err := report.Render(env, format)
			if err != nil {
				return &exitError{code: 4, message: fmt.Sprintf("render report: %v", err)}
			}
			if _, err := fmt.Fprint(cmd.OutOrStdout(), out); err != nil {
				return &exitError{code: 4, message: fmt.Sprintf("write report: %v", err)}
			}
			if code := report.ExitCode(p.Report.UnknownIs, env.Results); code != 0 {
				// The report is already on stdout; the exit code alone
				// communicates the verdict summary.
				return &exitError{code: code}
			}
			return nil
		},
	}
}
