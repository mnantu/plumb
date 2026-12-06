package report

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mnantu/plumb/internal/resilience/evaluate"
)

func dur(s string) *time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		panic(fmt.Sprintf("ParseDuration(%q): %v", s, err))
	}
	return &d
}

func TestBuild(t *testing.T) {
	rep := &evaluate.Report{
		Cluster:   "orders-db",
		UnknownIs: "fail",
		Results: []evaluate.Result{
			{
				Scenario: "zone-loss", Case: "eu-west-1a", Objective: "rpo",
				Target: dur("5s"), Verdict: "fail", Strength: "measured",
				Detail: "max lag 18s", Refs: []string{"REP-002"},
			},
			{
				Scenario: "primary-crash", Case: "primary", Objective: "rto",
				Derive: true, Verdict: "unknown", Strength: "estimated",
				Detail: "not derivable offline", // no Refs: must marshal as [] not null
			},
		},
		Notes: []evaluate.Note{
			{Scenario: "zone-loss", Case: "eu-west-1a", Text: "failover is manual", Refs: []string{"FO-001"}},
		},
	}

	env := Build("orders-db", "plumb/v1alpha1", rep, time.Date(2026, 12, 5, 10, 12, 0, 0, time.UTC))

	if env.ReportVersion != "1alpha1" {
		t.Errorf("ReportVersion = %q", env.ReportVersion)
	}
	if env.Tool != "pg-resilience" {
		t.Errorf("Tool = %q", env.Tool)
	}
	if env.GeneratedAt != "2026-12-05T10:12:00Z" {
		t.Errorf("GeneratedAt = %q", env.GeneratedAt)
	}
	if env.Results[0].Target != "5s" {
		t.Errorf("Results[0].Target = %q", env.Results[0].Target)
	}
	if env.Results[1].Target != "" {
		t.Errorf("derive result: Target = %q, want empty", env.Results[1].Target)
	}
	if !reflect.DeepEqual(env.Results[1].Evidence.Refs, []string{}) {
		t.Errorf("empty refs = %#v, want []", env.Results[1].Evidence.Refs)
	}
	if len(env.Notes) != 1 || env.Notes[0].Text != "failover is manual" {
		t.Errorf("Notes = %#v", env.Notes)
	}

	// Empty report must still render valid JSON with results: [].
	empty := Build("c", "plumb/v1alpha1", &evaluate.Report{Results: []evaluate.Result{}}, time.Time{})
	if len(empty.Results) != 0 {
		t.Fatalf("empty report: Results = %#v", empty.Results)
	}
}

func TestExitCode(t *testing.T) {
	res := func(verbatim ...string) []Result {
		out := make([]Result, len(verbatim))
		for i, v := range verbatim {
			out[i] = Result{Verdict: v}
		}
		return out
	}
	cases := []struct {
		unknownIs string
		results   []Result
		want      int
	}{
		{"fail", res("pass", "pass"), 0},
		{"warn", res("pass", "pass"), 0},
		{"pass", res("pass"), 0},
		{"", res("pass"), 0},
		{"fail", res("pass", "fail"), 1},
		{"pass", res("fail"), 1}, // a fail is a fail regardless of unknown_is
		{"fail", res("unknown", "unknown"), 1},
		{"", res("unknown"), 1}, // default is fail
		{"warn", res("unknown", "unknown"), 2},
		{"pass", res("unknown"), 0},
		{"fail", res("pass", "unknown"), 1},
		{"warn", res("pass", "unknown"), 2},
		{"pass", res("pass", "unknown"), 0},
		{"fail", res("unknown", "fail"), 1},
	}
	for _, c := range cases {
		if got := ExitCode(c.unknownIs, c.results); got != c.want {
			t.Errorf("ExitCode(%q, %v) = %d, want %d", c.unknownIs, c.results, got, c.want)
		}
	}
}

func TestRenderText(t *testing.T) {
	env := Envelope{
		ReportVersion: ReportVersion,
		Tool:          Tool,
		Cluster:       "orders-db",
		PolicyVersion: "plumb/v1alpha1",
		GeneratedAt:   "2026-12-05T10:12:00Z",
		Results: []Result{
			{
				Scenario: "zone-loss", Case: "eu-west-1a", Objective: "rpo",
				Target: "5s", Verdict: "fail",
				Evidence: Evidence{Strength: "measured", Detail: "max lag 18s at 2026-11-28 19:02", Refs: []string{"REP-002"}},
			},
			{
				Scenario: "zone-loss", Case: "eu-west-1a", Objective: "rto",
				Target: "2m", Verdict: "pass",
				Evidence: Evidence{Strength: "drilled", Detail: "71s to first write @ 0.9x peak", Refs: []string{}},
			},
			{
				Scenario: "zone-loss", Case: "eu-west-1b", Objective: "rto",
				Target: "2m", Verdict: "unknown",
				Evidence: Evidence{Strength: "estimated", Detail: "≥34s; no valid drill", Refs: []string{}},
			},
			{
				Scenario: "primary-crash", Case: "primary", Objective: "rpo",
				Target: "0s", Verdict: "fail",
				Evidence: Evidence{Strength: "proven", Detail: "synchronous_commit=local; no synchronous standby", Refs: []string{"REP-002"}},
			},
		},
		Notes: []Note{
			{Scenario: "zone-loss", Case: "eu-west-1b", Text: "failover is manual", Refs: []string{"FO-001"}},
		},
	}

	want := `orders-db · check · 2026-12-05T10:12Z · policy v1alpha1

zone-loss[eu-west-1a]  RPO ≤5s   FAIL     measured  max lag 18s at 2026-11-28 19:02   [REP-002]
zone-loss[eu-west-1a]  RTO ≤2m   PASS     drilled   71s to first write @ 0.9x peak
zone-loss[eu-west-1b]  RTO ≤2m   UNKNOWN  estimated ≥34s; no valid drill
  note: failover is manual   [FO-001]
primary-crash          RPO 0s    FAIL     proven    synchronous_commit=local; no synchronous standby   [REP-002]

1 pass · 2 fail · 1 unknown
`
	if got := RenderText(env); got != want {
		t.Errorf("RenderText mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// Single-case scenario: no [label] suffix.
	single := Envelope{
		Cluster: "orders-db",
		Results: []Result{
			{Scenario: "primary-crash", Case: "pg-primary", Objective: "rpo",
				Target: "0s", Verdict: "pass",
				Evidence: Evidence{Strength: "proven", Detail: "d", Refs: []string{}}},
		},
	}
	got := RenderText(single)
	if !contains(got, "primary-crash  RPO 0s   PASS") {
		t.Errorf("single-case scenario should render the bare name, got:\n%s", got)
	}
}

func TestRenderJSON(t *testing.T) {
	env := Envelope{
		ReportVersion: ReportVersion,
		Tool:          Tool,
		Cluster:       "orders-db",
		GeneratedAt:   "2026-12-05T10:12:00Z",
		Results: []Result{
			{
				Scenario: "zone-loss", Case: "eu-west-1a", Objective: "rpo",
				Target: "5s", Verdict: "fail",
				Evidence: Evidence{Strength: "measured", Detail: "max lag 18s", Refs: []string{"REP-002"}},
			},
			{
				Scenario: "primary-crash", Case: "primary", Objective: "rto",
				Verdict:  "unknown",
				Evidence: Evidence{Strength: "estimated", Detail: "not derivable", Refs: []string{}},
			},
		},
	}

	s, err := RenderJSON(env)
	if err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		t.Fatalf("unmarshal: %v", doc)
	}
	if doc["reportVersion"] != "1alpha1" || doc["tool"] != "pg-resilience" || doc["cluster"] != "orders-db" {
		t.Errorf("envelope fields = %v", doc)
	}
	if _, ok := doc["policyVersion"]; ok {
		t.Errorf("policyVersion must not appear in the JSON contract: %s", s)
	}
	results := doc["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("results = %v", results)
	}
	r0 := results[0].(map[string]any)
	if r0["scenario"] != "zone-loss" || r0["case"] != "eu-west-1a" || r0["objective"] != "rpo" ||
		r0["target"] != "5s" || r0["verdict"] != "fail" {
		t.Errorf("results[0] = %v", r0)
	}
	refs, _ := r0["evidence"].(map[string]any)["refs"].([]any)
	if len(refs) != 1 || refs[0] != "REP-002" {
		t.Errorf("results[0].evidence.refs = %v", refs)
	}
	r1 := results[1].(map[string]any)
	if _, ok := r1["target"]; ok {
		t.Errorf("derive result must omit target: %v", r1)
	}
	refs1 := r1["evidence"].(map[string]any)["refs"]
	if arr, _ := refs1.([]any); arr == nil || len(arr) != 0 {
		t.Errorf("empty refs must marshal as [], got %v", refs1)
	}
	if _, ok := doc["notes"]; ok {
		t.Errorf("no notes: the key must be omitted, got: %s", s)
	}

	if _, err := Render(env, "nope"); err == nil {
		t.Error("unknown format should error")
	}
}

func TestRenderMarkdown(t *testing.T) {
	env := Envelope{
		Cluster: "orders-db",
		Results: []Result{
			{Scenario: "zone-loss", Case: "eu-west-1a", Objective: "rpo",
				Target: "5s", Verdict: "fail",
				Evidence: Evidence{Strength: "measured", Detail: "max lag | 18s", Refs: []string{"REP-002"}}},
		},
		Notes: []Note{{Scenario: "zone-loss", Case: "eu-west-1a", Text: "manual failover", Refs: []string{"FO-001"}}},
	}
	got := RenderMarkdown(env)
	for _, want := range []string{
		"# orders-db · check",
		"| Case | Objective | Verdict | Evidence | Detail |",
		"| zone-loss | RPO ≤5s | **FAIL** | measured | max lag \\| 18s |",
		"> manual failover",
		"**0 pass · 1 fail · 0 unknown**",
	} {
		if !contains(got, want) {
			t.Errorf("markdown missing %q:\n%s", want, got)
		}
	}
}

func contains(s, sub string) bool {
	return strings.Contains(s, sub)
}
