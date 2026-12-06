// Package report owns the report envelope (the JSON contract), its text,
// markdown, and JSON renderers, and the verdict→exit-code mapping
// (docs/conventions.md §2 and §3).
//
// The JSON envelope is the contract: CI and the DBaaS depend on its shape
// via reportVersion. Text and markdown are renderers over the same data.
package report

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/mnantu/plumb/internal/resilience/evaluate"
)

// ReportVersion is the version of the JSON report schema. It is
// independent of the binary version so consumers can depend on the shape
// without tracking releases.
const ReportVersion = "1alpha1"

// Tool names this binary in the envelope.
const Tool = "pg-resilience"

// Envelope is the JSON report contract (docs/conventions.md §2).
type Envelope struct {
	ReportVersion string   `json:"reportVersion"`
	Tool          string   `json:"tool"`
	Cluster       string   `json:"cluster"`
	PolicyVersion string   `json:"-"` // text-renderer header only, not part of the JSON contract
	GeneratedAt   string   `json:"generatedAt"`
	Results       []Result `json:"results"`
	Notes         []Note   `json:"notes,omitempty"`
}

// Result is one objective × case verdict.
type Result struct {
	Scenario  string   `json:"scenario"`
	Case      string   `json:"case"`
	Objective string   `json:"objective"`
	Target    string   `json:"target,omitempty"` // duration string ("5s"); absent for derive
	Verdict   string   `json:"verdict"`
	Evidence  Evidence `json:"evidence"`
}

// Evidence carries the verdict's strength, human-readable detail, and the
// rule refs that justify it.
type Evidence struct {
	Strength string   `json:"strength"`
	Detail   string   `json:"detail"`
	Refs     []string `json:"refs"`
}

// Note is an informational finding attached to a case. Notes never change a
// verdict and never affect the exit code.
type Note struct {
	Scenario string   `json:"scenario"`
	Case     string   `json:"case"`
	Text     string   `json:"text"`
	Refs     []string `json:"refs,omitempty"`
}

// Build converts an evaluated report into the envelope, stamped at now.
// policyVersion is the policy's apiVersion (e.g. "plumb/v1alpha1"), shown
// in the text header.
func Build(cluster, policyVersion string, r *evaluate.Report, now time.Time) Envelope {
	env := Envelope{
		ReportVersion: ReportVersion,
		Tool:          Tool,
		Cluster:       cluster,
		PolicyVersion: policyVersion,
		GeneratedAt:   now.UTC().Format(time.RFC3339),
		Results:       make([]Result, len(r.Results)),
	}
	for i, res := range r.Results {
		env.Results[i] = Result{
			Scenario:  res.Scenario,
			Case:      res.Case,
			Objective: res.Objective,
			Verdict:   res.Verdict,
			Evidence: Evidence{
				Strength: res.Strength,
				Detail:   res.Detail,
				Refs:     nonNil(res.Refs),
			},
		}
		if res.Target != nil {
			env.Results[i].Target = res.Target.String()
		}
	}
	if len(r.Notes) > 0 {
		env.Notes = make([]Note, len(r.Notes))
		for i, n := range r.Notes {
			env.Notes[i] = Note{Scenario: n.Scenario, Case: n.Case, Text: n.Text, Refs: n.Refs}
		}
	}
	return env
}

func nonNil(refs []string) []string {
	if refs == nil {
		return []string{}
	}
	return refs
}

// ExitCode maps verdicts to the process exit code (docs/conventions.md §3):
//
//	0  all pass
//	1  at least one objective failed
//	2  unknowns only — no objective passed or failed (honors unknown_is)
//
// A run with unknowns but no failures (e.g. some pass, some unknown)
// defers to unknownIs, the policy's report.unknown_is: fail (exit 1, the
// default), warn (exit 2), pass (exit 0).
func ExitCode(unknownIs string, results []Result) int {
	unknown := 0
	for _, r := range results {
		switch r.Verdict {
		case "fail":
			return 1
		case "pass":
			// keep counting unknowns
		default:
			unknown++
		}
	}
	if unknown == 0 {
		return 0 // all pass
	}
	switch unknownIs {
	case "pass":
		return 0
	case "warn":
		return 2
	default: // "fail" and unset
		return 1
	}
}

// Render renders the envelope in the requested format (text, markdown, or
// json; the empty format is text).
func Render(env Envelope, format string) (string, error) {
	switch format {
	case "", "text":
		return RenderText(env), nil
	case "markdown":
		return RenderMarkdown(env), nil
	case "json":
		return RenderJSON(env)
	default:
		return "", fmt.Errorf("unknown format %q (want text, markdown, or json)", format)
	}
}

// RenderJSON renders the contract: the envelope as indented JSON.
func RenderJSON(env Envelope) (string, error) {
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}
