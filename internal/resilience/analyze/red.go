package analyze

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mnantu/plumb/internal/resilience/scenario"
	"github.com/mnantu/plumb/internal/topology"
)

// RED rules: what survives after the primary's domain goes away.

// Red runs the RED-001..004 catalog on one case.
func Red(t *topology.Topology, c scenario.Case) []Finding {
	var out []Finding
	if c.PrimaryLost {
		out = append(out, red001(t, c), red002(t, c), red003(t, c))
	} else {
		out = append(out,
			pass("RED-001", fmt.Sprintf("primary survives %s", lostLabel(c))),
			red002(t, c),
			pass("RED-003", fmt.Sprintf("no re-routing required: primary survives %s", lostLabel(c))),
		)
	}
	out = append(out, red004(t, c))
	return out
}

// red001 — RED-001: a promotable standby survives (not nofailover, not lost).
func red001(t *topology.Topology, c scenario.Case) Finding {
	survivors := survivingPromotable(t, c)
	if len(survivors) == 0 {
		// Distinguish "none exist" from "all lost" so the reader knows
		// what to fix.
		if len(t.PromotableStandbys()) == 0 {
			return fail("RED-001", "no promotable standby is declared (all standbys missing or tagged nofailover)")
		}
		return fail("RED-001", fmt.Sprintf("every promotable standby is in %s: no candidate to promote", lostLabel(c)))
	}
	return pass("RED-001", fmt.Sprintf("promotable standby survives: %s", strings.Join(survivors, ", ")))
}

// red002 — RED-002: etcd quorum survives. "Not declared" is never a pass:
// the finding explains why quorum cannot be established.
func red002(t *topology.Topology, c scenario.Case) Finding {
	if len(t.Consensus) == 0 {
		return unknown("RED-002",
			"etcd is not declared: quorum cannot be proven to survive "+lostLabel(c)+
				" (failover needs quorum; if etcd lives in a single zone, the quorum dies with it)")
	}
	// A node loss removes that node's consensus member, if any.
	alive := 0
	for _, m := range t.Consensus {
		inLostZone := false
		for _, z := range c.Zones {
			if m.Zone == z {
				inLostZone = true
			}
		}
		inLostNode := false
		for _, n := range c.Nodes {
			if m.Name == n {
				inLostNode = true
			}
		}
		if !inLostZone && !inLostNode {
			alive++
		}
	}
	quorum := len(t.Consensus)/2 + 1
	if alive >= quorum {
		return pass("RED-002", fmt.Sprintf("etcd quorum survives: %d of %d voters alive (quorum %d)", alive, len(t.Consensus), quorum))
	}
	return fail("RED-002", fmt.Sprintf("etcd quorum lost: only %d of %d voters survive (quorum %d)", alive, len(t.Consensus), quorum))
}

// red003 — RED-003: a router instance survives in a domain that reaches the
// new primary.
func red003(t *topology.Topology, c scenario.Case) Finding {
	routers := t.Routers
	if len(routers) == 0 {
		return unknown("RED-003", "no router is declared: cannot prove clients can reach the new primary after "+lostLabel(c))
	}
	total, survivors := 0, 0
	var survivorZones []string
	for _, r := range routers {
		for _, z := range sortedZoneKeys(r.Instances) {
			n := r.Instances[z]
			for i := 0; i < n; i++ {
				total++
				id := r.Kind + "/" + r.Name + "/" + z
				if i > 0 {
					id += fmt.Sprintf("#%d", i)
				}
				lost := c.ZoneLost(z) || c.ComponentLost(id)
				if lost {
					continue
				}
				survivors++
				survivorZones = append(survivorZones, id)
			}
		}
	}
	if survivors == 0 {
		if total == 0 {
			return fail("RED-003", "no router instance is declared: clients cannot reach the new primary")
		}
		return fail("RED-003", fmt.Sprintf("no router instance survives %s: clients cannot reach the new primary", lostLabel(c)))
	}
	sort.Strings(survivorZones)
	return pass("RED-003", fmt.Sprintf("router survives: %s", strings.Join(survivorZones, ", ")))
}

// red004 — RED-004: storage domain match (informational).
func red004(t *topology.Topology, c scenario.Case) Finding {
	zones := t.Zones()
	if len(zones) <= 1 {
		f := pass("RED-004", fmt.Sprintf("single failure domain (%s): no cross-domain storage mismatch possible", strings.Join(zones, ", ")))
		f.Info = true
		return f
	}
	f := pass("RED-004", fmt.Sprintf("storage spans %d zones (%s); data loss is bounded by replication, not placement",
		len(zones), strings.Join(zones, ", ")))
	f.Info = true
	return f
}

// --- helpers --------------------------------------------------------------

// survivingPromotable lists promotable standbys that are not lost by c,
// sorted by name.
func survivingPromotable(t *topology.Topology, c scenario.Case) []string {
	var out []string
	for _, n := range t.PromotableStandbys() {
		if c.ZoneLost(n.Zone) || c.NodeLost(n.Name) {
			continue
		}
		out = append(out, n.Name)
	}
	sort.Strings(out)
	return out
}

// sortedZoneKeys returns a router's instance zones in stable order.
func sortedZoneKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for z := range m {
		out = append(out, z)
	}
	sort.Strings(out)
	return out
}
