package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Golden tests for the M1 done-when (PLAN.md §18): each fixture topology in
// testdata/policies/ must produce exactly the planned verdicts, report
// content, and exit code. The golden reports live in testdata/golden/ with
// the timestamp pinned (the report embeds time.Now()).

// checkFixture is one row of the done-when table: the policy file (by name)
// and the exit code its report must produce.
type checkFixture struct {
	name     string
	exitCode int
}

// fixtures is the M1 done-when table (PLAN.md §18, §13):
//
//	2-zone      one zone holds the quorum   -> 2 fail (exit 1)
//	3-zone      healthy quorum spread       -> all viable, bound unproven (exit 0, unknown_is: pass)
//	async-only  pure async replication      -> nothing provable (exit 2, unknown_is: warn)
//	strict-sync strict sync, 2-zone quorum  -> nothing provable offline (exit 2, unknown_is: warn)
//	etcd-skewed voters pile on primary zone -> 1 pass, 2 fail, 1 unknown (exit 1)
var fixtures = []checkFixture{
	{name: "2-zone", exitCode: 1},
	{name: "3-zone", exitCode: 0},
	{name: "async-only", exitCode: 2},
	{name: "strict-sync", exitCode: 2},
	{name: "etcd-skewed", exitCode: 1},
}

func policyPath(name string) string {
	return filepath.Join("testdata", "policies", name+".yaml")
}

func goldenPath(name, ext string) string {
	return filepath.Join("testdata", "golden", name+"."+ext)
}

// runCmd executes a fresh root command with the given args and captures
// stdout and stderr separately (the report goes to stdout, diagnostics to
// stderr).
func runCmd(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := newRootCmd()
	out, errBuf := &bytes.Buffer{}, &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(errBuf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errBuf.String(), err
}

// exitCodeOf maps a command outcome to the process exit code, exactly like
// main.run does: *exitError carries its planned code, anything else is a
// runtime error (4).
func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	return 4
}

var (
	// textHeaderTS matches the minute-precision timestamp in the text
	// report header.
	textHeaderTS = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}Z`)
	// jsonGeneratedAt matches the RFC3339 timestamp in the JSON envelope.
	jsonGeneratedAt = regexp.MustCompile(`"generatedAt": "[^"]*"`)
)

func normalizeText(s string) string {
	return textHeaderTS.ReplaceAllString(s, "2026-01-02T15:04Z")
}

func normalizeJSON(s string) string {
	return jsonGeneratedAt.ReplaceAllString(s, `"generatedAt": "2026-01-02T15:04:05Z"`)
}

func reportMismatch(t *testing.T, label, got, want string) {
	t.Helper()
	t.Fatalf("%s mismatch:\n--- got ---\n%s\n--- want ---\n%s", label, got, want)
}

// TestCheckTextGolden pins the exact text report of every fixture.
func TestCheckTextGolden(t *testing.T) {
	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			want, err := os.ReadFile(goldenPath(fx.name, "text"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}
			out, _, err := runCmd(t, "check", policyPath(fx.name))
			if err != nil && exitCodeOf(err) == 0 {
				t.Fatalf("check failed unexpectedly: %v", err)
			}
			got := normalizeText(out)
			if got != string(want) {
				reportMismatch(t, "text", got, string(want))
			}
		})
	}
}

// TestCheckJSONGolden pins the exact JSON contract of every fixture, and
// asserts the envelope identity that consumers depend on.
func TestCheckJSONGolden(t *testing.T) {
	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			want, err := os.ReadFile(goldenPath(fx.name, "json"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}
			out, _, err := runCmd(t, "check", "--format", "json", policyPath(fx.name))
			if err != nil && exitCodeOf(err) == 0 {
				t.Fatalf("check failed unexpectedly: %v", err)
			}
			got := normalizeJSON(out)
			if got != string(want) {
				reportMismatch(t, "json", got, string(want))
			}

			var env struct {
				ReportVersion string `json:"reportVersion"`
				Tool          string `json:"tool"`
				Cluster       string `json:"cluster"`
				Results       []struct {
					Verdict string `json:"verdict"`
				} `json:"results"`
			}
			if err := json.Unmarshal([]byte(got), &env); err != nil {
				t.Fatalf("golden is not valid JSON: %v", err)
			}
			if env.ReportVersion != "1alpha1" {
				t.Errorf("reportVersion = %q, want %q", env.ReportVersion, "1alpha1")
			}
			if env.Tool != "pg-resilience" {
				t.Errorf("tool = %q, want %q", env.Tool, "pg-resilience")
			}
			if env.Cluster == "" {
				t.Error("cluster name is empty in the JSON envelope")
			}
		})
	}
}

// TestCheckExitCodes pins the done-when exit codes (PLAN.md §18): the five
// fixtures must land on 1, 0, 2, 2, 1.
func TestCheckExitCodes(t *testing.T) {
	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			_, _, err := runCmd(t, "check", policyPath(fx.name))
			if code := exitCodeOf(err); code != fx.exitCode {
				t.Fatalf("exit code = %d, want %d (err: %v)", code, fx.exitCode, err)
			}
		})
	}
}

// TestCheckErrorPaths pins the non-verdict exit codes (docs/conventions.md
// §3): invalid policy is 3, everything that keeps the tool from running is 4.
func TestCheckErrorPaths(t *testing.T) {
	// Note: *exitError messages are printed by main, not by cobra
	// (SilenceErrors), so assertions read the returned error, not stderr.
	t.Run("invalid policy exits 3", func(t *testing.T) {
		_, _, err := runCmd(t, "check", policyPath("invalid"))
		if code := exitCodeOf(err); code != 3 {
			t.Fatalf("exit code = %d, want 3 (err: %v)", code, err)
		}
		if !strings.Contains(err.Error(), "invalid policy") {
			t.Errorf("error should say the policy is invalid; got: %v", err)
		}
	})

	t.Run("missing policy exits 4", func(t *testing.T) {
		_, _, err := runCmd(t, "check", policyPath("does-not-exist"))
		if code := exitCodeOf(err); code != 4 {
			t.Fatalf("exit code = %d, want 4 (err: %v)", code, err)
		}
		if !strings.Contains(err.Error(), "cannot read policy") {
			t.Errorf("error should name the read failure; got: %v", err)
		}
	})

	t.Run("unknown format exits 4", func(t *testing.T) {
		_, _, err := runCmd(t, "check", "--format", "yaml", policyPath("2-zone"))
		if code := exitCodeOf(err); code != 4 {
			t.Fatalf("exit code = %d, want 4 (err: %v)", code, err)
		}
		if !strings.Contains(err.Error(), "invalid --format") {
			t.Errorf("error should name the bad flag; got: %v", err)
		}
	})

	t.Run("unknown log level exits 4", func(t *testing.T) {
		_, _, err := runCmd(t, "check", "--log-level", "noisy", policyPath("2-zone"))
		if code := exitCodeOf(err); code != 4 {
			t.Fatalf("exit code = %d, want 4 (err: %v)", code, err)
		}
		if !strings.Contains(err.Error(), "invalid --log-level") {
			t.Errorf("error should name the bad flag; got: %v", err)
		}
	})

	t.Run("missing argument exits 4", func(t *testing.T) {
		_, _, err := runCmd(t, "check")
		if code := exitCodeOf(err); code != 4 {
			t.Fatalf("exit code = %d, want 4 (err: %v)", code, err)
		}
	})
}

// TestCheckUnknownIs pins the report.unknown_is mapping (docs/conventions.md
// §3) on the all-unknown async-only fixture: warn exits 2, pass exits 0,
// fail exits 1.
func TestCheckUnknownIs(t *testing.T) {
	base, err := os.ReadFile(policyPath("async-only"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	baseStr := string(base)
	for _, tc := range []struct {
		unknownIs string
		exitCode  int
	}{
		{"warn", 2},
		{"pass", 0},
		{"fail", 1},
	} {
		t.Run(tc.unknownIs, func(t *testing.T) {
			// The fixture ships with unknown_is: warn; rewrite the report
			// block for the other two rows. The comment on line 4 also
			// mentions the setting, so anchor on the block's indentation to
			// hit the real one.
			data := baseStr
			if tc.unknownIs != "warn" {
				modified := strings.Replace(baseStr, "\n  unknown_is: warn", "\n  unknown_is: "+tc.unknownIs, 1)
				if modified == baseStr {
					t.Fatal("fixture does not contain 'unknown_is: warn' in the report block; test setup is wrong")
				}
				data = modified
			}
			path := filepath.Join(t.TempDir(), "policy.yaml")
			if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
				t.Fatalf("write policy: %v", err)
			}
			_, _, err := runCmd(t, "check", path)
			if code := exitCodeOf(err); code != tc.exitCode {
				t.Fatalf("exit code = %d, want %d (unknown_is: %s)", code, tc.exitCode, tc.unknownIs)
			}
		})
	}
}

// TestValidateGolden pins the validate subcommand: valid policy exits 0 and
// says so, invalid exits 3, unreadable exits 4.
func TestValidateGolden(t *testing.T) {
	t.Run("valid policy exits 0", func(t *testing.T) {
		out, _, err := runCmd(t, "validate", policyPath("2-zone"))
		if code := exitCodeOf(err); code != 0 {
			t.Fatalf("exit code = %d, want 0 (err: %v)", code, err)
		}
		if !strings.Contains(out, "policy OK") {
			t.Errorf("validate output should confirm the policy; got: %s", out)
		}
	})

	t.Run("invalid policy exits 3", func(t *testing.T) {
		_, _, err := runCmd(t, "validate", policyPath("invalid"))
		if code := exitCodeOf(err); code != 3 {
			t.Fatalf("exit code = %d, want 3 (err: %v)", code, err)
		}
		if !strings.Contains(err.Error(), "invalid policy") {
			t.Errorf("error should say the policy is invalid; got: %v", err)
		}
	})

	t.Run("missing policy exits 4", func(t *testing.T) {
		_, _, err := runCmd(t, "validate", policyPath("does-not-exist"))
		if code := exitCodeOf(err); code != 4 {
			t.Fatalf("exit code = %d, want 4 (err: %v)", code, err)
		}
		if !strings.Contains(err.Error(), "cannot read policy") {
			t.Errorf("error should name the read failure; got: %v", err)
		}
	})
}

// TestSchemaCommand pins the schema subcommand: valid JSON on stdout, the
// declared schema identity, and the root required-fields set.
func TestSchemaCommand(t *testing.T) {
	out, _, err := runCmd(t, "schema")
	if err != nil {
		t.Fatalf("schema command failed: %v", err)
	}

	if !strings.HasSuffix(out, "\n") {
		t.Error("schema output should end with a newline")
	}

	var doc struct {
		Schema   string         `json:"$schema"`
		ID       string         `json:"$id"`
		Required []string       `json:"required"`
		Props    map[string]any `json:"properties"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	if doc.Schema != "https://json-schema.org/draft/2020-12/schema" {
		t.Errorf("$schema = %q", doc.Schema)
	}
	if doc.ID == "" {
		t.Error("$id is empty")
	}
	wantRequired := map[string]bool{
		"apiVersion": true, "kind": true, "metadata": true,
		"cluster": true, "scenarios": true, "objectives": true,
	}
	if len(doc.Required) != len(wantRequired) {
		t.Errorf("required = %v, want %v", doc.Required, sortedKeys(wantRequired))
	}
	for _, k := range doc.Required {
		if !wantRequired[k] {
			t.Errorf("required contains unexpected %q", k)
		}
	}
	for k := range wantRequired {
		if _, ok := doc.Props[k]; !ok {
			t.Errorf("properties should define %q", k)
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// TestCheckMarkdown pins the markdown renderer shape on the 2-zone fixture.
func TestCheckMarkdown(t *testing.T) {
	out, _, err := runCmd(t, "check", "--format", "markdown", policyPath("2-zone"))
	if err != nil && exitCodeOf(err) == 0 {
		t.Fatalf("check failed unexpectedly: %v", err)
	}
	for _, want := range []string{
		"# shop-prod · check",
		"| Case | Objective | Verdict | Evidence | Detail |",
		"| --- | --- | --- | --- | --- |",
		"zone-loss[zone-a]",
		"**PASS**",
		"**FAIL**",
		"**2 pass · 2 fail · 0 unknown**",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown report should contain %q; got:\n%s", want, out)
		}
	}
}
