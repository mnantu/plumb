// Package analyze implements the M1 rule catalog (PLAN.md §9): pure, offline
// rules that derive findings about a failure case from the declared topology
// alone. Rules take no I/O and no live evidence; their verdicts carry an
// intrinsic evidence strength.
//
// A Finding is one rule's view of one case. The evaluate layer combines the
// findings into per-objective verdicts (PLAN.md §13).
package analyze

import (
	"sort"
	"strings"
	"time"

	"github.com/mnantu/plumb/internal/resilience/scenario"
)

// Verdict values shared with the report contract (lowercase; the text
// renderer uppercases them).
const (
	VerdictPass    = "pass"
	VerdictFail    = "fail"
	VerdictUnknown = "unknown"
)

// Finding is the outcome of one rule on one case.
type Finding struct {
	// Rule is the rule ID (e.g. "RED-001").
	Rule string

	// Verdict is the rule-level verdict.
	Verdict string

	// Detail is a human-readable justification.
	Detail string

	// Value carries a rule-specific quantity the evaluate layer compares
	// against an objective target (FO-003 RTO bound, RT-001 re-route time).
	// Zero means "no quantity" for rules that don't produce one.
	Value time.Duration

	// Info marks informational rules (RED-004, FO-004): reported for
	// context, never failing an objective.
	Info bool

	// Caveat is a note attached to an otherwise positive finding (e.g.
	// REP-002's remote_* caveat, surfaced as REP-003).
	Caveat string
}

// Refs returns the finding's rule ID as an evidence reference list.
func (f Finding) Refs() []string {
	if f.Rule == "" {
		return nil
	}
	return []string{f.Rule}
}

// catalog is the rule ID → intrinsic evidence strength map (PLAN.md §9).
var catalog = map[string]string{
	"RED-001": "proven",
	"RED-002": "proven",
	"RED-003": "proven",
	"RED-004": "proven",
	"REP-001": "proven",
	"REP-002": "proven",
	"REP-003": "proven",
	"REP-004": "proven",
	"FO-001":  "proven",
	"FO-002":  "proven",
	"FO-003":  "estimated",
	"FO-004":  "proven",
	"RT-001":  "proven",
}

// Rules lists the full M1 rule catalog, sorted by ID.
func Rules() []string {
	ids := make([]string, 0, len(catalog))
	for id := range catalog {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Strength reports a rule's intrinsic evidence strength. Unknown rule IDs
// fall back to the weakest strength so that reports never overclaim.
func Strength(rule string) string {
	if s, ok := catalog[rule]; ok {
		return s
	}
	return "estimated"
}

// pass/fail/unknown builders keep rule files terse.
func pass(rule, detail string) Finding {
	return Finding{Rule: rule, Verdict: VerdictPass, Detail: detail}
}

func fail(rule, detail string) Finding {
	return Finding{Rule: rule, Verdict: VerdictFail, Detail: detail}
}

func unknown(rule, detail string) Finding {
	return Finding{Rule: rule, Verdict: VerdictUnknown, Detail: detail}
}

// lostLabel renders the case's loss set for detail strings, e.g.
// "zone eu-west-1a" / "node n1" / "component etcd".
func lostLabel(c scenario.Case) string {
	parts := make([]string, 0, len(c.Zones)+len(c.Nodes)+len(c.Components))
	for _, z := range c.Zones {
		parts = append(parts, "zone "+z)
	}
	for _, n := range c.Nodes {
		parts = append(parts, "node "+n)
	}
	for _, comp := range c.Components {
		parts = append(parts, "component "+comp)
	}
	return strings.Join(parts, ", ")
}
