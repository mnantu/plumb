// Package main implements the pg-resilience command-line tool.
//
// pg-resilience is the first tool in the plumb toolbox. It answers one
// question about a PostgreSQL cluster under a specified failure: how much
// acknowledged data could be lost, and how long could writes be down?
package main

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"
)

// Build-time metadata. These are injected at release time via -ldflags
// (e.g. -X main.version=1.2.3) and fall back to development values.
var (
	version = "0.0.0-dev"
	commit  = "dev"
	date    = "unknown"
)

// Global flags (docs/conventions.md §1).
var (
	// format selects the report renderer: text (default), markdown, or json.
	format string
	// logLevel is the slog level: debug, info (default), warn, or error.
	logLevel string
	// evidenceDB is the path to the evidence database. M1 is offline and
	// never opens it; the flag exists now so scripts and later milestones
	// can pass it without changing the interface.
	evidenceDB string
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

M1 covers the offline core:

  pg-resilience schema             print the policy JSON Schema
  pg-resilience validate <file>    check that a policy is valid
  pg-resilience check <file>       evaluate the declared topology and
                                   report RPO/RTO verdicts

Live-cluster evidence (lag series, failover drills) lands in later
milestones.`,
		Version:       version,
		SilenceErrors: true, // main owns error output and the exit code
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateGlobalFlags(cmd); err != nil {
				return err
			}
			return setupLogging(cmd)
		},
	}
	root.PersistentFlags().StringVar(&format, "format", "text", "report format: text, markdown, or json")
	root.PersistentFlags().StringVar(&logLevel, "log-level", "info", "log level: debug, info, warn, or error")
	root.PersistentFlags().StringVar(&evidenceDB, "evidence-db", "", "path to the evidence database (reserved for live-cluster milestones; M1 does not open it)")
	root.AddCommand(newVersionCmd())
	root.AddCommand(newSchemaCmd())
	root.AddCommand(newValidateCmd())
	root.AddCommand(newCheckCmd())
	return root
}

// validateGlobalFlags rejects an unknown --format before any subcommand runs
// so a bad value is a runtime error (exit 4) regardless of which command is
// invoked. --log-level is validated in setupLogging; --evidence-db is
// reserved and never inspected in M1.
func validateGlobalFlags(cmd *cobra.Command) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text", "markdown", "json":
		return nil
	default:
		return &exitError{code: 4, message: fmt.Sprintf("invalid --format %q (want text, markdown, or json)", format)}
	}
}

// setupLogging configures the process logger from --log-level. Logs go to
// stderr as structured JSON so a piped report on stdout stays clean
// (docs/conventions.md §6). M1 logs no credentials; later milestones must
// keep that property.
func setupLogging(cmd *cobra.Command) error {
	levelStr, _ := cmd.Flags().GetString("log-level")
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "", "info":
		level = slog.LevelInfo
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		return &exitError{code: 4, message: fmt.Sprintf("invalid --log-level %q (want debug, info, warn, or error)", levelStr)}
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: level})))
	return nil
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
