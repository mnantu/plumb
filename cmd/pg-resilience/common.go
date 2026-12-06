package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/mnantu/plumb/internal/config"
)

// exitError carries a planned exit code (docs/conventions.md §3) through
// cobra's error path. A non-empty message is printed to stderr by main; an
// empty message means the code is informational (e.g. check verdicts) and
// must not produce an error line.
type exitError struct {
	code    int
	message string
}

func (e *exitError) Error() string { return e.message }

// readPolicyFile reads the policy document named by args, mapping I/O
// failures to a runtime error (exit 4): the tool could not run at all.
func readPolicyFile(args []string) ([]byte, error) {
	path := args[0]
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &exitError{code: 4, message: fmt.Sprintf("cannot read policy %s: %v", path, err)}
	}
	return data, nil
}

// parsePolicy runs the M1 validation pipeline (shape, cross-field,
// credential hygiene). Invalid policies exit 3; non-blocking warnings are
// returned for the caller to surface on stderr.
func parsePolicy(cmd *cobra.Command, data []byte) (*config.Policy, []string, error) {
	p, warnings, err := config.Parse(data)
	if err != nil {
		return nil, nil, &exitError{code: 3, message: fmt.Sprintf("invalid policy: %v", err)}
	}
	printWarnings(cmd, warnings)
	return p, warnings, nil
}

// printWarnings surfaces non-blocking validation warnings on stderr so the
// stdout report stream stays clean.
func printWarnings(cmd *cobra.Command, warnings []string) {
	for _, w := range warnings {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+w)
	}
}
