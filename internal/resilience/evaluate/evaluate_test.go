package evaluate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mnantu/plumb/internal/config"
	"github.com/mnantu/plumb/internal/resilience"
	"github.com/mnantu/plumb/internal/resilience/evaluate"
)

// syncThreeZone is the canonical healthy 3-zone topology: one primary, two
// standbys, commit "on" with a quorum-1 clause over both standbys, 3-voter
// etcd spread one-per-zone, and a pgbouncer in every zone.
//
// Failover timing: ttl 30s + loop_wait 10s + promotion 4s + re-pointing
// (3x2s + 15s) = a 65s (1m5s) FO-003 bound.
const syncThreeZone = `
apiVersion: plumb/v1alpha1
kind: ResiliencePolicy
metadata:
  name: sync3
cluster:
  failover_manager: patroni
  declared:
    nodes:
      - {name: db-1, zone: z1, role: primary}
      - {name: db-2, zone: z2, role: standby}
      - {name: db-3, zone: z3, role: standby}
    replication:
      synchronous_commit: on
      synchronous_standby_names: {mode: quorum, count: 1, members: [db-2, db-3]}
      synchronous_mode: true
    failover: {ttl: 30s, loop_wait: 10s}
    consensus:
      - {name: etcd-1, zone: z1}
      - {name: etcd-2, zone: z2}
      - {name: etcd-3, zone: z3}
    routers:
      - name: pooler
        kind: pgbouncer
        instances: {z1: 1, z2: 1, z3: 1}
        failover_timing: {health_check_interval: 2s, dns_ttl: 15s}
`

func evalPolicy(t *testing.T, scenarios string, objectives string) *evaluate.Report {
	t.Helper()
	doc := syncThreeZone + "scenarios:\n" + scenarios + "objectives:\n" + objectives
	p, _, err := config.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	top, err := resilience.FromPolicy(p)
	if err != nil {
		t.Fatalf("resilience.FromPolicy: %v", err)
	}
	rep, err := evaluate.Evaluate(context.Background(), p, &top)
	if err != nil {
		t.Fatalf("evaluate.Evaluate: %v", err)
	}
	return rep
}

// result finds the objective's result for the case labeled case in scenario.
func result(t *testing.T, rep *evaluate.Report, scenario, objective, caseLabel string) *evaluate.Result {
	t.Helper()
	for i := range rep.Results {
		r := &rep.Results[i]
		if r.Scenario == scenario && r.Objective == objective && r.Case == caseLabel {
			return r
		}
	}
	t.Fatalf("no result for scenario %q objective %q case %q (results: %+v)", scenario, objective, caseLabel, rep.Results)
	return nil
}

// single-case scenarios render the case as the bare scenario name.
func check(t *testing.T, r *evaluate.Result, verdict, strength, detailSub string) {
	t.Helper()
	if r.Verdict != verdict {
		t.Errorf("verdict = %q, want %q (detail: %s)", r.Verdict, verdict, r.Detail)
	}
	if r.Strength != strength {
		t.Errorf("strength = %q, want %q", r.Strength, strength)
	}
	if detailSub != "" && !strings.Contains(r.Detail, detailSub) {
		t.Errorf("detail %q does not contain %q", r.Detail, detailSub)
	}
}

// TestPrimaryLostProvenRPO: every single-zone loss of the 3-zone sync
// topology must prove RPO 0 (surviving standby, commit on, quorum intact)
// while the RTO stays unknown with its estimated bound in the derive detail.
func TestPrimaryLostProvenRPO(t *testing.T) {
	rep := evalPolicy(t,
		`  - name: z1-loss
    lose: {zone: z1}
  - name: z2-loss
    lose: {zone: z2}
  - name: z3-loss
    lose: {zone: z3}
`,
		`  - scenario: z1-loss
    rpo: 0s
    rto: derive
  - scenario: z2-loss
    rpo: 0s
    rto: derive
  - scenario: z3-loss
    rpo: 0s
    rto: derive
`)

	for _, s := range []string{"z1-loss", "z2-loss", "z3-loss"} {
		// A single-zone case is labeled by the loss itself: the zone.
		label := strings.TrimSuffix(s, "-loss")
		r := result(t, rep, s, "rpo", label)
		check(t, r, "pass", "proven", "synchronous quorum satisfiable")
		if len(r.Refs) != 3 || r.Refs[0] != "RED-001" || r.Refs[1] != "REP-002" || r.Refs[2] != "REP-004" {
			t.Errorf("%s rpo refs = %v, want [RED-001 REP-002 REP-004]", s, r.Refs)
		}

		d := result(t, rep, s, "rto", label)
		check(t, d, "unknown", "estimated", "1m5s")
		if !d.Derive || d.Target != nil {
			t.Errorf("%s rto derive = %v target = %v, want derive true / target nil", s, d.Derive, d.Target)
		}
	}
}

// TestBoundExceedsTarget: the static FO-003 lower bound (1m5s) above a 1m
// target must fail with strength estimated — and only when the bound
// actually exceeds the target.
func TestBoundExceedsTarget(t *testing.T) {
	fail := evalPolicy(t,
		`  - name: z1-loss
    lose: {zone: z1}
`,
		`  - scenario: z1-loss
    rpo: 0s
    rto: 1m
`)
	r := result(t, fail, "z1-loss", "rto", "z1")
	check(t, r, "fail", "estimated", "exceeds target")
	if r.Target == nil {
		t.Errorf("target is nil, want 1m")
	}

	pass := evalPolicy(t,
		`  - name: z1-loss
    lose: {zone: z1}
`,
		`  - scenario: z1-loss
    rpo: 0s
    rto: 2m
`)
	r = result(t, pass, "z1-loss", "rto", "z1")
	check(t, r, "unknown", "estimated", "drill required")
}

// TestPrimarySurvives: with primary_placement current, losing a zone that
// does not hold the primary must pass both objectives by definition, while
// losing the primary's zone falls back to the failover path.
func TestPrimarySurvives(t *testing.T) {
	body := "cluster:\n  primary_placement: current\n  failover_manager: patroni\n"
	doc := strings.Replace(syncThreeZone, "cluster:\n  failover_manager: patroni\n", body, 1)

	p, _, err := config.Parse([]byte(doc + `
scenarios:
  - name: z2-loss
    lose: {zone: z2}
  - name: z1-loss
    lose: {zone: z1}
objectives:
  - scenario: z2-loss
    rpo: 0s
    rto: 2m
  - scenario: z1-loss
    rpo: 0s
    rto: 2m
`))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	top, err := resilience.FromPolicy(p)
	if err != nil {
		t.Fatalf("resilience.FromPolicy: %v", err)
	}
	rep, err := evaluate.Evaluate(context.Background(), p, &top)
	if err != nil {
		t.Fatalf("evaluate.Evaluate: %v", err)
	}

	check(t, result(t, rep, "z2-loss", "rpo", "z2"), "pass", "proven", "no failover")
	check(t, result(t, rep, "z2-loss", "rto", "z2"), "pass", "proven", "writes continue")
	check(t, result(t, rep, "z1-loss", "rpo", "z1"), "pass", "proven", "synchronous quorum satisfiable")
	check(t, result(t, rep, "z1-loss", "rto", "z1"), "unknown", "estimated", "drill required")
}

// TestStrictStall: when the surviving standby set can no longer satisfy the
// synchronous clause and strict mode is on, writes stall — an RTO hard fail
// (proven) even though a promotable standby exists; RPO cannot be proven.
func TestStrictStall(t *testing.T) {
	doc := syncThreeZone + `
scenarios:
  - name: z2-loss
    lose: {zone: z2}
  - name: z3-loss
    lose: {zone: z3}
objectives:
  - scenario: z2-loss
    rpo: 0s
    rto: 5m
  - scenario: z3-loss
    rpo: 0s
    rto: 5m
`
	// Keep only db-2 in the synchronous clause: db-3 survives z2-loss but
	// cannot satisfy the clause, so strict mode stalls writes.
	doc = strings.Replace(doc, "members: [db-2, db-3]", "members: [db-2]", 1)
	doc = strings.Replace(doc, "synchronous_mode: true", "synchronous_mode: true\n      synchronous_mode_strict: true", 1)

	p, _, err := config.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	top, err := resilience.FromPolicy(p)
	if err != nil {
		t.Fatalf("resilience.FromPolicy: %v", err)
	}
	rep, err := evaluate.Evaluate(context.Background(), p, &top)
	if err != nil {
		t.Fatalf("evaluate.Evaluate: %v", err)
	}

	// z2 holds the only synchronous standby: stall.
	check(t, result(t, rep, "z2-loss", "rto", "z2"), "fail", "proven", "writes stall")
	check(t, result(t, rep, "z2-loss", "rpo", "z2"), "unknown", "estimated", "synchronous quorum unsatisfiable")

	// z3 holds db-3, which is not in the clause; db-2 survives z3-loss,
	// the clause is satisfiable, and failover is merely unproven.
	check(t, result(t, rep, "z3-loss", "rto", "z3"), "unknown", "estimated", "drill required")
	check(t, result(t, rep, "z3-loss", "rpo", "z3"), "pass", "proven", "synchronous quorum satisfiable")
}

// TestHardFailsBeatBound: a RED hard fail (etcd quorum lost) must fail the
// RTO with strength proven regardless of how generous the target is, and
// not fail when quorum survives.
func TestHardFailsBeatBound(t *testing.T) {
	doc := syncThreeZone + `
scenarios:
  - name: z1-loss
    lose: {zone: z1}
  - name: z2-loss
    lose: {zone: z2}
objectives:
  - scenario: z1-loss
    rpo: 0s
    rto: 10m
  - scenario: z2-loss
    rpo: 0s
    rto: 10m
`
	// Cluster all etcd voters in z1: losing z1 loses quorum.
	doc = strings.Replace(doc, "- {name: etcd-2, zone: z2}", "- {name: etcd-2, zone: z1}", 1)
	doc = strings.Replace(doc, "- {name: etcd-3, zone: z3}", "- {name: etcd-3, zone: z1}", 1)

	p, _, err := config.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	top, err := resilience.FromPolicy(p)
	if err != nil {
		t.Fatalf("resilience.FromPolicy: %v", err)
	}
	rep, err := evaluate.Evaluate(context.Background(), p, &top)
	if err != nil {
		t.Fatalf("evaluate.Evaluate: %v", err)
	}

	check(t, result(t, rep, "z1-loss", "rto", "z1"), "fail", "proven", "failover impossible")
	check(t, result(t, rep, "z1-loss", "rpo", "z1"), "pass", "proven", "")
	check(t, result(t, rep, "z2-loss", "rto", "z2"), "unknown", "estimated", "drill required")
}

// TestNoStandbySurvives: when no promotable standby survives, RPO cannot be
// proven and the RTO hard-fails (proven) on RED-001.
func TestNoStandbySurvives(t *testing.T) {
	doc := `
apiVersion: plumb/v1alpha1
kind: ResiliencePolicy
metadata: {name: two-zone}
cluster:
  failover_manager: patroni
  declared:
    nodes:
      - {name: db-1, zone: z1, role: primary}
      - {name: db-2, zone: z2, role: standby}
    replication:
      synchronous_commit: on
      synchronous_standby_names: {mode: quorum, count: 1, members: [db-2]}
    failover: {ttl: 30s, loop_wait: 10s}
    consensus:
      - {name: etcd-1, zone: z1}
      - {name: etcd-2, zone: z2}
    routers:
      - name: pooler
        kind: pgbouncer
        instances: {z1: 1, z2: 1}
        failover_timing: {health_check_interval: 2s, dns_ttl: 15s}
scenarios:
  - name: z2-loss
    lose: {zone: z2}
objectives:
  - scenario: z2-loss
    rpo: 0s
    rto: 5m
`
	p, _, err := config.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	top, err := resilience.FromPolicy(p)
	if err != nil {
		t.Fatalf("resilience.FromPolicy: %v", err)
	}
	rep, err := evaluate.Evaluate(context.Background(), p, &top)
	if err != nil {
		t.Fatalf("evaluate.Evaluate: %v", err)
	}

	check(t, result(t, rep, "z2-loss", "rpo", "z2"), "unknown", "estimated", "no surviving promotable standby")
	check(t, result(t, rep, "z2-loss", "rto", "z2"), "fail", "proven", "failover impossible")
}

// TestPureAsync: without a synchronous clause nothing can prove RPO 0
// offline; the RTO stays unknown (failover is viable but unproven).
func TestPureAsync(t *testing.T) {
	doc := syncThreeZone + `
scenarios:
  - name: z1-loss
    lose: {zone: z1}
objectives:
  - scenario: z1-loss
    rpo: 0s
    rto: 5m
`
	doc = strings.Replace(doc, "    replication:\n      synchronous_commit: on\n      synchronous_standby_names: {mode: quorum, count: 1, members: [db-2, db-3]}\n      synchronous_mode: true\n", "", 1)

	p, _, err := config.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	top, err := resilience.FromPolicy(p)
	if err != nil {
		t.Fatalf("resilience.FromPolicy: %v", err)
	}
	rep, err := evaluate.Evaluate(context.Background(), p, &top)
	if err != nil {
		t.Fatalf("evaluate.Evaluate: %v", err)
	}

	r := result(t, rep, "z1-loss", "rpo", "z1")
	check(t, r, "unknown", "estimated", "pure async")
	if len(r.Refs) != 2 {
		t.Errorf("rpo refs = %v, want [RED-001 REP-002]", r.Refs)
	}
	check(t, result(t, rep, "z1-loss", "rto", "z1"), "unknown", "estimated", "drill required")
}

// TestNotes: informational findings surface as notes with their rule refs,
// without producing objective results.
func TestNotes(t *testing.T) {
	rep := evalPolicy(t,
		`  - name: z1-loss
    lose: {zone: z1}
`,
		`  - scenario: z1-loss
    rpo: 0s
    rto: 2m
`)

	if len(rep.Results) != 2 {
		t.Fatalf("results = %d, want 2 (rpo + rto)", len(rep.Results))
	}
	var sawRule func(rid string) bool
	sawRule = func(rid string) bool {
		for _, n := range rep.Notes {
			for _, r := range n.Refs {
				if r == rid {
					return true
				}
			}
		}
		return false
	}
	for _, rid := range []string{"RED-004", "FO-001", "FO-004"} {
		if !sawRule(rid) {
			t.Errorf("no note references %s; notes = %+v", rid, rep.Notes)
		}
	}
	for _, n := range rep.Notes {
		if n.Scenario != "z1-loss" || n.Case != "z1" || n.Text == "" {
			t.Errorf("malformed note: %+v", n)
		}
	}
}
