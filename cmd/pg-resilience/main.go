package main

import (
	"errors"
	"fmt"
	"os"
)

func main() {
	os.Exit(run())
}

// run executes the CLI and maps its outcome to the planned exit codes
// (docs/conventions.md §3):
//
//	0  all pass (or a non-check command succeeded)
//	1  at least one objective failed
//	2  unknowns only, per report.unknown_is
//	3  invalid policy — nothing was evaluated
//	4  runtime error — the tool could not run at all
//
// Errors without a planned code (flag misuse, unexpected failures) are
// runtime errors: exit 4.
func run() int {
	err := Execute()
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.message != "" {
			_, _ = fmt.Fprintln(os.Stderr, "error: "+ee.message)
		}
		return ee.code
	}
	_, _ = fmt.Fprintln(os.Stderr, "error: "+err.Error())
	return 4
}
