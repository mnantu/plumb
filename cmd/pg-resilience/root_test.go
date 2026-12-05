package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestNewRootCmdBasics checks the command's identity fields are set.
func TestNewRootCmdBasics(t *testing.T) {
	cmd := newRootCmd()

	if got, want := cmd.Use, "pg-resilience"; got != want {
		t.Errorf("Use = %q, want %q", got, want)
	}
	if cmd.Short == "" {
		t.Error("Short description is empty")
	}
	if cmd.Long == "" {
		t.Error("Long description is empty")
	}
	if cmd.Version != version {
		t.Errorf("Version = %q, want %q", cmd.Version, version)
	}
}

// TestHelpExplainsPurpose verifies the --help output explains what the tool
// is for, in the spirit of the plan's framing (data loss + write downtime
// under a specified failure).
func TestHelpExplainsPurpose(t *testing.T) {
	cmd := newRootCmd()
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs([]string{"--help"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute(--help) returned error: %v", err)
	}

	out := strings.ToLower(buf.String())
	for _, want := range []string{"pg-resilience", "data", "writes", "failure"} {
		if !strings.Contains(out, strings.ToLower(want)) {
			t.Errorf("--help output should mention %q; got:\n%s", want, buf.String())
		}
	}
}

// TestNoArgsPrintsHelpAndSucceeds verifies that invoking the binary with no
// arguments (the M0 "empty binary" case) shows help and does not error.
func TestNoArgsPrintsHelpAndSucceeds(t *testing.T) {
	cmd := newRootCmd()
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs(nil)

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() with no args returned error: %v", err)
	}

	if !strings.Contains(buf.String(), "pg-resilience") {
		t.Errorf("no-arg output should mention the tool name; got:\n%s", buf.String())
	}
}

// TestVersionFlag verifies --version reports the injected version string.
func TestVersionFlag(t *testing.T) {
	cmd := newRootCmd()
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs([]string{"--version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute(--version) returned error: %v", err)
	}

	if !strings.Contains(buf.String(), version) {
		t.Errorf("--version output should contain %q; got:\n%s", version, buf.String())
	}
}

// TestVersionSubcommand verifies the `version` subcommand reports the full
// build metadata (version, commit, date) so an operator can identify the exact
// build.
func TestVersionSubcommand(t *testing.T) {
	cmd := newRootCmd()
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs([]string{"version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute(version) returned error: %v", err)
	}

	for _, want := range []string{version, commit, date} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("version output should contain %q; got:\n%s", want, buf.String())
		}
	}
}
