package analyze

import (
	"fmt"
	"time"

	"github.com/mnantu/plumb/internal/resilience/scenario"
	"github.com/mnantu/plumb/internal/topology"
)

// FO rules: what the failover machinery does when the primary is gone.
//
// The RTO bound (PLAN §9 FO-003) decomposes failover time into:
//
//	ttl + loop_wait + promotion + re-route
//
// where promotion and the re-route fall count are documented operational
// constants of the stack, not policy inputs.

const (
	// promotionBudget is the documented cost of the Patroni promotion path
	// (leader acquisition + pg_promote + first serveable transaction).
	promotionBudget = 4 * time.Second
	// fallCount is the documented number of failed health checks a router
	// needs before it switches away from the dead primary.
	fallCount = 3
)

// Fo runs the FO-001..004 catalog on one case. Failover rules only apply
// when the case takes the primary out of the cluster; a case where the
// primary survives needs no failover, so no FO finding is emitted.
func Fo(t *topology.Topology, c scenario.Case) []Finding {
	if !c.PrimaryLost {
		return nil
	}
	return []Finding{fo001(t), fo002(t), fo003(t), fo004(t)}
}

// fo001 — FO-001: maximum_lag_on_failover refuses lagging candidates. The
// guard itself is sound, but its effect on RTO is undecidable offline: lag
// is live data, and a refusal turns failover into manual recovery.
func fo001(t *topology.Topology) Finding {
	if t.Failover.MaxLagOnFailover > 0 {
		return unknown("FO-001", fmt.Sprintf(
			"maximum_lag_on_failover=%s: a lagging standby would be refused, which protects RPO but pushes recovery into the manual path (lag is live data; a drill is required to bound it)",
			t.Failover.MaxLagOnFailover.String()))
	}
	f := pass("FO-001", "no lag guard: a lagging standby could be promoted (RPO risk during failover)")
	f.Info = true
	return f
}

// fo002 — FO-002: nofailover tags shrink the promotion candidate set.
func fo002(t *topology.Topology) Finding {
	excluded := 0
	for _, n := range t.Standbys() {
		if n.HasTag("nofailover") {
			excluded++
		}
	}
	if excluded > 0 {
		f := pass("FO-002", fmt.Sprintf("%d standby tagged nofailover is excluded from promotion candidates", excluded))
		f.Info = true
		return f
	}
	return pass("FO-002", "all standbys are promotable (no nofailover tags)")
}

// fo003 — FO-003: the RTO bound. The finding carries the bound in Value and
// a verdict of unknown (a drill is required to confirm the real RTO); the
// evaluate layer refines it against the objective's RTO target.
func fo003(t *topology.Topology) Finding {
	bound := t.Failover.TTL + t.Failover.LoopWait + promotionBudget
	part := fmt.Sprintf("ttl %s + loop_wait %s + promotion ~%s",
		t.Failover.TTL.String(), t.Failover.LoopWait.String(), promotionBudget.String())
	if rr := rerouteTime(t); rr > 0 {
		bound += rr
		part += fmt.Sprintf(" + re-route ~%s (health checks + DNS TTL)", rr.String())
	}
	f := unknown("FO-003", fmt.Sprintf("estimated failover bound ≥ %s (%s); a drill is required to confirm the real RTO", bound.String(), part))
	f.Value = bound
	return f
}

// fo004 — FO-004: failsafe_mode (informational).
func fo004(t *topology.Topology) Finding {
	if t.Failover.FailsafeMode {
		f := pass("FO-004", "failsafe_mode=on: Patroni may promote on DCS loss (best effort, weakens quorum guarantees)")
		f.Info = true
		return f
	}
	f := pass("FO-004", "failsafe_mode=off: failover requires a healthy DCS quorum")
	f.Info = true
	return f
}

// rerouteTime is the slowest router's re-pointing time: fallCount health
// checks plus the DNS TTL clients must wait.
func rerouteTime(t *topology.Topology) time.Duration {
	var max time.Duration
	for _, r := range t.Routers {
		v := time.Duration(fallCount)*r.HealthCheckInterval + r.DNSTTL
		if v > max {
			max = v
		}
	}
	return max
}
