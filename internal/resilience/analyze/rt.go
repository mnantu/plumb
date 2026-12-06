package analyze

import (
	"fmt"

	"github.com/mnantu/plumb/internal/resilience/scenario"
	"github.com/mnantu/plumb/internal/topology"
)

// RT rules: client re-routing time after a failover.

// Rt runs the RT-001 catalog on one case. Re-routing is only needed when the
// primary is lost and a router exists; otherwise the rule does not apply.
func Rt(t *topology.Topology, c scenario.Case) []Finding {
	if !c.PrimaryLost || len(t.Routers) == 0 {
		return nil
	}
	rr := rerouteTime(t)
	f := unknown("RT-001", fmt.Sprintf(
		"client re-route time ≈ %s (slowest router: %d failed health checks + DNS TTL); a drill is required to confirm client behavior",
		rr.String(), fallCount))
	f.Value = rr
	return []Finding{f}
}
