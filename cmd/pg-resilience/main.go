package main

import (
	"os"
)

func main() {
	// Execute already prints usage/help and a human-readable error for
	// flag and unknown-command failures. Any non-nil error is therefore a
	// runtime failure of the CLI itself, which we map to a non-zero exit
	// code. (The plumb verdict exit-code table — 0 pass, 1 fail, 2 unknown,
	// 3 invalid config, 4 runtime error — applies to the check/assess
	// commands that land in later milestones.)
	if err := Execute(); err != nil {
		os.Exit(1)
	}
}
