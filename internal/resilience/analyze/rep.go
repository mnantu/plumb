package analyze

import (
	"fmt"

	"github.com/mnantu/plumb/internal/resilience/scenario"
	"github.com/mnantu/plumb/internal/topology"
)

// REP rules: what the replication write-route guarantees after a loss.

// Rep runs the REP-001..004 catalog on one case. REP-004 is emitted only
// when a synchronous clause is declared: without one it is vacuous.
func Rep(t *topology.Topology, c scenario.Case) []Finding {
	var out []Finding
	if c.PrimaryLost {
		out = append(out, rep001(t, c))
	} else {
		out = append(out, pass("REP-001", fmt.Sprintf("primary survives %s: acknowledged writes stay on the primary", lostLabel(c))))
	}
	if syncDeclared(t) {
		out = append(out, rep004(t, c))
	}
	out = append(out, rep002(t))
	return out
}

// syncDeclared reports whether the policy declares synchronous standbys at
// all. Absent clause = pure async replication.
func syncDeclared(t *topology.Topology) bool {
	s := t.Replication.SyncStandbyNames
	return s.Count > 0 || len(s.Members) > 0
}

// syncCandidates returns the standbys named by the clause, in priority order.
// An empty member list means all eligible standbys.
func syncCandidates(t *topology.Topology) []topology.Node {
	s := t.Replication.SyncStandbyNames
	if len(s.Members) == 0 {
		return t.SyncEligibleStandbys()
	}
	var out []topology.Node
	for _, name := range s.Members {
		if n, ok := t.FindNode(name); ok && n.Role == topology.RoleStandby {
			out = append(out, n)
		}
	}
	return out
}

// syncSatisfiable reports whether the survivors can satisfy the declared
// clause, and how many candidates survive.
func syncSatisfiable(t *topology.Topology, c scenario.Case) (bool, int) {
	s := t.Replication.SyncStandbyNames
	candidates := syncCandidates(t)
	alive := 0
	aliveNames := make([]string, 0, len(candidates))
	for _, n := range candidates {
		if c.ZoneLost(n.Zone) || c.NodeLost(n.Name) {
			continue
		}
		alive++
		aliveNames = append(aliveNames, n.Name)
	}
	switch s.Mode {
	case topology.SyncNamesPriority:
		// FIRST n: the first n in priority order must survive.
		need := s.Count
		if need > len(candidates) {
			need = len(candidates)
		}
		for _, n := range candidates[:need] {
			if c.ZoneLost(n.Zone) || c.NodeLost(n.Name) {
				return false, alive
			}
		}
		return true, alive
	default: // quorum: ANY n
		return alive >= s.Count, alive
	}
}

func clauseLabel(t *topology.Topology) string {
	s := t.Replication.SyncStandbyNames
	if s.Mode == topology.SyncNamesPriority {
		return fmt.Sprintf("FIRST %d", s.Count)
	}
	return fmt.Sprintf("ANY %d", s.Count)
}

// rep001 — REP-001: the surviving sync set is sufficient under the declared
// strict setting.
func rep001(t *topology.Topology, c scenario.Case) Finding {
	if !syncDeclared(t) {
		return unknown("REP-001",
			"no synchronous standby is declared: replication is pure async, so RPO 0 cannot be proven after "+lostLabel(c))
	}
	satisfiable, alive := syncSatisfiable(t, c)
	need := clauseLabel(t)
	if satisfiable {
		detail := fmt.Sprintf("%s still satisfiable: %d candidate survives after %s", need, alive, lostLabel(c))
		if t.Replication.SynchronousModeStrict {
			detail += " (strict mode: writes stay synchronous)"
		}
		return pass("REP-001", detail)
	}
	candidates := len(syncCandidates(t))
	if t.Replication.SynchronousModeStrict {
		return fail("REP-001", fmt.Sprintf(
			"writes stall: strict mode and only %d of %d sync candidates survive (%s required)", alive, candidates, need))
	}
	return fail("REP-001", fmt.Sprintf(
		"RPO 0 no longer guaranteed: only %d of %d sync candidates survive (%s required); new writes degrade to async",
		alive, candidates, need))
}

// rep002 — REP-002: synchronous_commit supports the claimed RPO.
func rep002(t *topology.Topology) Finding {
	commit := t.Replication.SynchronousCommit
	if commit.SupportsRPO0() {
		f := pass("REP-002", fmt.Sprintf("synchronous_commit=%s: commits are not acknowledged before a standby has them", commit))
		if caveat := commit.RPO0Caveat(); caveat != "" {
			f.Caveat = caveat + " (REP-003)"
		}
		return f
	}
	if commit == topology.CommitLocal || commit == topology.CommitOff {
		return fail("REP-002", fmt.Sprintf("synchronous_commit=%s: commits are not guaranteed to reach a standby, so RPO 0 cannot hold", commit))
	}
	return unknown("REP-002", fmt.Sprintf("synchronous_commit=%s: unrecognized commit level", commit))
}

// rep004 — REP-004: ANY n / FIRST n satisfiable by survivors.
func rep004(t *topology.Topology, c scenario.Case) Finding {
	satisfiable, alive := syncSatisfiable(t, c)
	need := clauseLabel(t)
	candidates := len(syncCandidates(t))
	if satisfiable {
		return pass("REP-004", fmt.Sprintf("%s satisfiable: %d of %d candidates survive %s", need, alive, candidates, lostLabel(c)))
	}
	return fail("REP-004", fmt.Sprintf("%s not satisfiable: only %d of %d candidates survive %s", need, alive, candidates, lostLabel(c)))
}
