// Package evaluate maps per-case rule findings to objective verdicts (RPO,
// RTO) per docs/conventions.md §13 and PLAN.md §13.
//
// M1 is declared-only: every verdict is derived from the static rule
// catalog (internal/resilience/analyze). A verdict is `pass` or `fail` only
// where the topology plus commit guarantees prove it offline; otherwise it
// is `unknown` — the value a lag series (M2) or a failover drill (M3) would
// supply. `derive` objectives ask for the tightest value that would pass:
// they pass with `0` where failover is unnecessary or impossible for a
// proven reason, and are `unknown` where only measurement can bound them.
package evaluate

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mnantu/plumb/internal/config"
	"github.com/mnantu/plumb/internal/resilience/analyze"
	"github.com/mnantu/plumb/internal/resilience/scenario"
	"github.com/mnantu/plumb/internal/topology"
)

// Objective names in the report.
const (
	ObjectiveRPO = "rpo"
	ObjectiveRTO = "rto"
)

// Verdict values (lowercase; the text renderer upper-cases them).
const (
	VerdictPass    = "pass"
	VerdictFail    = "fail"
	VerdictUnknown = "unknown"
)

// Strength is the evidence vocabulary (docs/conventions.md §4). M1 uses only
// "proven" and "estimated".
const (
	StrengthProven    = "proven"
	StrengthEstimated = "estimated"
)

// Result is one objective verdict for one scenario case.
type Result struct {
	Scenario  string
	Case      string
	Objective string
	Target    *time.Duration // nil for derive and unset targets
	Derive    bool
	Verdict   string
	Strength  string
	Detail    string
	Refs      []string
}

// Note is an informational finding for a case. Notes are reported but never
// affect a verdict or the exit code.
type Note struct {
	Scenario string
	Case     string
	Text     string
	Refs     []string
}

// Report is the complete offline evaluation of one policy against one
// topology.
type Report struct {
	Cluster   string
	UnknownIs string
	Results   []Result
	Notes     []Note
}

// Evaluate expands every objective scenario into cases, runs the rule
// catalog on each case, and maps the findings to RPO/RTO verdicts.
func Evaluate(ctx context.Context, p *config.Policy, t *topology.Topology) (*Report, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	objectives := make(map[string]config.Objective, len(p.Objectives))
	for _, o := range p.Objectives {
		objectives[o.Scenario] = o
	}
	cases, err := scenario.Expand(p, *t)
	if err != nil {
		return nil, fmt.Errorf("expand scenarios: %w", err)
	}
	names := make([]string, 0, len(cases))
	for name := range cases {
		names = append(names, name)
	}
	sort.Strings(names)

	rep := &Report{Cluster: p.Metadata.Name, UnknownIs: p.Report.UnknownIs}
	for _, name := range names {
		o, ok := objectives[name]
		if !ok {
			continue
		}
		for _, c := range cases[name] {
			fs := collect(t, c)
			if o.RPO.Raw != "" {
				rep.Results = append(rep.Results, rpo(c, o.RPO, t, fs))
			}
			if o.RTO.Raw != "" {
				rep.Results = append(rep.Results, rto(c, o.RTO, t, fs))
			}
			rep.Notes = append(rep.Notes, notes(c, fs)...)
		}
	}
	return rep, nil
}

// collect runs the full static rule catalog for one case.
func collect(t *topology.Topology, c scenario.Case) []analyze.Finding {
	var fs []analyze.Finding
	fs = append(fs, analyze.Red(t, c)...)
	fs = append(fs, analyze.Rep(t, c)...)
	fs = append(fs, analyze.Fo(t, c)...)
	fs = append(fs, analyze.Rt(t, c)...)
	return fs
}

func finding(fs []analyze.Finding, rule string) *analyze.Finding {
	for i := range fs {
		if fs[i].Rule == rule {
			return &fs[i]
		}
	}
	return nil
}

func anyFail(fs []analyze.Finding, rules ...string) *analyze.Finding {
	for _, r := range rules {
		if f := finding(fs, r); f != nil && f.Verdict == analyze.VerdictFail {
			return f
		}
	}
	return nil
}

// survivingPromotable reports whether at least one promotable standby is
// outside the lost set (the RED-001 condition, as a boolean).
func survivingPromotable(t *topology.Topology, c scenario.Case) bool {
	for _, s := range t.PromotableStandbys() {
		if c.ZoneLost(s.Zone) || c.NodeLost(s.Name) {
			continue
		}
		return true
	}
	return false
}

// stall reports the REP-001 finding when strict synchronous replication is
// unsatisfiable under the case's loss — the writes-stall condition.
func stall(t *topology.Topology, fs []analyze.Finding) *analyze.Finding {
	if f := finding(fs, "REP-001"); f != nil && f.Verdict == analyze.VerdictFail && t.Replication.SynchronousModeStrict {
		return f
	}
	return nil
}

func durationPtr(v config.Value) *time.Duration {
	if v.Derive || v.Raw == "" {
		return nil
	}
	d := v.Duration
	return &d
}

func newResult(c scenario.Case, v config.Value, objective string, refs []string) Result {
	return Result{
		Scenario:  c.Scenario,
		Case:      c.Label,
		Objective: objective,
		Target:    durationPtr(v),
		Derive:    v.Derive,
		Refs:      refs,
	}
}

// rpo renders the RPO verdict for one case (docs/conventions.md §13).
func rpo(c scenario.Case, v config.Value, t *topology.Topology, fs []analyze.Finding) Result {
	refs := []string{"RED-001", "REP-002"}
	if finding(fs, "REP-004") != nil {
		refs = append(refs, "REP-004")
	}
	base := newResult(c, v, ObjectiveRPO, refs)
	caveat := t.Replication.SynchronousCommit.RPO0Caveat()

	if !c.PrimaryLost {
		base.Verdict, base.Strength = VerdictPass, StrengthProven
		base.Detail = "primary survives: committed data remains on the primary (RPO 0 by definition, no failover)"
		return base
	}

	// Primary lost: the proven-0 path needs a surviving promotable standby,
	// a commit guarantee that durably places data on standbys, and a
	// satisfiable synchronous quorum under this loss. Anything else cannot
	// be bounded offline — a lag series (M2) or a drill (M3) is required.
	standby := survivingPromotable(t, c)
	quorumOK := false
	if f := finding(fs, "REP-004"); f != nil {
		quorumOK = f.Verdict == analyze.VerdictPass
	}
	if standby && t.Replication.SynchronousCommit.SupportsRPO0() && quorumOK {
		base.Verdict, base.Strength = VerdictPass, StrengthProven
		base.Detail = "proven-0 path: surviving promotable standby, commit guarantee intact, synchronous quorum satisfiable under this loss"
		if caveat != "" {
			base.Detail += "; " + caveat
		}
		return base
	}

	base.Verdict, base.Strength = VerdictUnknown, StrengthEstimated
	var why []string
	if !standby {
		why = append(why, "no surviving promotable standby (RED-001)")
	}
	if !t.Replication.SynchronousCommit.SupportsRPO0() {
		why = append(why, fmt.Sprintf("commit guarantee does not durably place data on standbys (REP-002: %s)", t.Replication.SynchronousCommit))
	}
	if f := finding(fs, "REP-004"); f == nil {
		why = append(why, "no synchronous clause: replication is pure async (REP-001)")
	} else if !quorumOK {
		why = append(why, "synchronous quorum unsatisfiable under this loss (REP-004)")
	}
	if base.Derive {
		base.Detail = "not derivable offline: " + strings.Join(why, "; ") +
			" — a lag series (M2) or a failover drill (M3) bounds the value"
	} else {
		base.Detail = "offline cannot prove RPO 0: " + strings.Join(why, "; ") +
			" — requires lag measurement (M2) or a failover drill (M3)"
	}
	return base
}

// rto renders the RTO verdict for one case (docs/conventions.md §13).
func rto(c scenario.Case, v config.Value, t *topology.Topology, fs []analyze.Finding) Result {
	base := newResult(c, v, ObjectiveRTO, []string{"FO-003", "RED-001", "RED-002", "RED-003"})

	if !c.PrimaryLost {
		if f := stall(t, fs); f != nil {
			base.Verdict, base.Strength = VerdictFail, StrengthProven
			base.Detail = "strict synchronous replication unsatisfiable: writes stall until quorum returns (REP-001)"
			return base
		}
		base.Verdict, base.Strength = VerdictPass, StrengthProven
		base.Detail = "primary survives: writes continue on the primary"
		if f := finding(fs, "REP-001"); f != nil && f.Verdict == analyze.VerdictFail {
			base.Detail += "; degrades to async until quorum returns (REP-001)"
		}
		return base
	}

	// Primary lost: proven impossibilities fail first, then the estimated
	// bound is checked against the target, and what remains is unproven.
	if f := anyFail(fs, "RED-001", "RED-002", "RED-003"); f != nil {
		base.Verdict, base.Strength = VerdictFail, StrengthProven
		base.Detail = "failover impossible under this loss: " + f.Detail
		return base
	}
	if f := stall(t, fs); f != nil {
		base.Verdict, base.Strength = VerdictFail, StrengthProven
		base.Detail = "strict synchronous replication unsatisfiable after failover: writes stall (REP-001)"
		return base
	}

	bound := time.Duration(0)
	if f := finding(fs, "FO-003"); f != nil {
		bound = f.Value
	}
	if !base.Derive && bound > 0 {
		if target := base.Target; target != nil && bound > *target {
			base.Verdict, base.Strength = VerdictFail, StrengthEstimated
			base.Detail = fmt.Sprintf("estimated failover bound %s exceeds target %s (FO-003)", bound, *target)
			return base
		}
	}

	base.Verdict, base.Strength = VerdictUnknown, StrengthEstimated
	if base.Derive {
		if bound > 0 {
			base.Detail = fmt.Sprintf("not derivable offline: estimated bound %s (FO-003); a drill supplies the tightest passing value", bound)
		} else {
			base.Detail = "not derivable offline: no failover path to bound — a drill is required"
		}
	} else {
		base.Detail = "failover viable but unproven: estimated bound within target — drill required to confirm (FO-003)"
		if f := finding(fs, "FO-001"); f != nil && f.Verdict == analyze.VerdictUnknown {
			base.Detail += "; manual promotion path with committed tail to replay (FO-001)"
		}
	}
	return base
}

// notes collects the informational findings for a case.
func notes(c scenario.Case, fs []analyze.Finding) []Note {
	var out []Note
	for _, f := range fs {
		if f.Info {
			out = append(out, Note{Scenario: c.Scenario, Case: c.Label, Text: f.Detail, Refs: f.Refs()})
		}
	}
	return out
}
