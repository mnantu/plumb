package analyze

import (
	"strings"
	"testing"
	"time"

	"github.com/mnantu/plumb/internal/resilience/scenario"
	"github.com/mnantu/plumb/internal/topology"
)

// testTopology is a 3-zone Patroni cluster: primary db-1 in z1, sync standbys
// db-2/db-3 in z2/z3, a 3-voter etcd spread one per zone, and a pgbouncer in
// z1/z2.
func testTopology() *topology.Topology {
	return &topology.Topology{
		Name:             "orders-db",
		FailoverManager:  "patroni",
		PrimaryPlacement: topology.PrimaryAny,
		Nodes: []topology.Node{
			{Name: "db-1", Zone: "z1", Role: topology.RolePrimary},
			{Name: "db-2", Zone: "z2", Role: topology.RoleStandby},
			{Name: "db-3", Zone: "z3", Role: topology.RoleStandby},
		},
		Replication: topology.ReplicationConfig{
			SynchronousCommit: topology.CommitOn,
			SyncStandbyNames: topology.SyncStandbyNames{
				Mode:    topology.SyncNamesQuorum,
				Count:   1,
				Members: []string{"db-2", "db-3"},
			},
		},
		Failover: topology.FailoverConfig{
			TTL:      30 * time.Second,
			LoopWait: 10 * time.Second,
		},
		Consensus: []topology.ConsensusMember{
			{Name: "etcd-1", Zone: "z1"},
			{Name: "etcd-2", Zone: "z2"},
			{Name: "etcd-3", Zone: "z3"},
		},
		Routers: []topology.Router{
			{
				Kind:                "pgbouncer",
				Name:                "pgb",
				Instances:           map[string]int{"z1": 1, "z2": 1},
				HealthCheckInterval: 1 * time.Second,
				DNSTTL:              0,
			},
		},
	}
}

func zoneLoss(zone string, lostNodes ...string) scenario.Case {
	return scenario.Case{
		Scenario:    "zone-loss",
		Label:       zone,
		Zones:       []string{zone},
		Nodes:       lostNodes,
		PrimaryLost: zone == "z1",
	}
}

func nodeLoss(name string) scenario.Case {
	return scenario.Case{
		Scenario:    "node-loss",
		Label:       name,
		Nodes:       []string{name},
		PrimaryLost: name == "db-1",
	}
}

// find returns the finding for rule in fs, or nil.
func find(fs []Finding, rule string) *Finding {
	for i := range fs {
		if fs[i].Rule == rule {
			return &fs[i]
		}
	}
	return nil
}

func assertVerdict(t *testing.T, fs []Finding, rule, want string) {
	t.Helper()
	f := find(fs, rule)
	if f == nil {
		t.Fatalf("%s: no finding produced", rule)
	}
	if f.Verdict != want {
		t.Fatalf("%s: verdict = %q, want %q (detail: %s)", rule, f.Verdict, want, f.Detail)
	}
}

func TestRed(t *testing.T) {
	t.Run("zone loss with survivors passes RED-001/002/003", func(t *testing.T) {
		top := testTopology()
		fs := Red(top, zoneLoss("z1", "db-1"))
		assertVerdict(t, fs, "RED-001", VerdictPass)
		assertVerdict(t, fs, "RED-002", VerdictPass)
		assertVerdict(t, fs, "RED-003", VerdictPass)
		if f := find(fs, "RED-004"); f == nil || !f.Info {
			t.Fatalf("RED-004 should be informational, got %+v", f)
		}
	})

	t.Run("primary survives short-circuits RED-001/003", func(t *testing.T) {
		top := testTopology()
		fs := Red(top, zoneLoss("z2", "db-2"))
		assertVerdict(t, fs, "RED-001", VerdictPass)
		assertVerdict(t, fs, "RED-003", VerdictPass)
		if !strings.Contains(find(fs, "RED-003").Detail, "no re-routing required") {
			t.Fatalf("RED-003 detail = %q", find(fs, "RED-003").Detail)
		}
	})

	t.Run("every promotable standby lost fails RED-001", func(t *testing.T) {
		top := testTopology()
		// Both standbys in one lost zone.
		top.Nodes[1].Zone = "z1"
		top.Nodes[2].Zone = "z1"
		fs := Red(top, scenario.Case{
			Scenario: "zone-loss", Label: "z1",
			Zones: []string{"z1"}, Nodes: []string{"db-1", "db-2", "db-3"}, PrimaryLost: true,
		})
		assertVerdict(t, fs, "RED-001", VerdictFail)
	})

	t.Run("no consensus declared is unknown, never pass", func(t *testing.T) {
		top := testTopology()
		top.Consensus = nil
		assertVerdict(t, Red(top, zoneLoss("z1", "db-1")), "RED-002", VerdictUnknown)
	})

	t.Run("skewed etcd loses quorum on the skewed zone", func(t *testing.T) {
		top := testTopology()
		top.Consensus = []topology.ConsensusMember{
			{Name: "etcd-1", Zone: "z1"},
			{Name: "etcd-2", Zone: "z1"},
			{Name: "etcd-3", Zone: "z2"},
		}
		assertVerdict(t, Red(top, zoneLoss("z1", "db-1")), "RED-002", VerdictFail)
		assertVerdict(t, Red(top, zoneLoss("z2", "db-2")), "RED-002", VerdictPass)
	})

	t.Run("node loss counts as voter loss", func(t *testing.T) {
		top := testTopology()
		// 2 voters; losing one node breaks quorum (need 2).
		top.Consensus = []topology.ConsensusMember{
			{Name: "etcd-1", Zone: "z1"},
			{Name: "etcd-2", Zone: "z2"},
		}
		fs := Red(top, nodeLoss("etcd-2"))
		assertVerdict(t, fs, "RED-002", VerdictFail)
	})

	t.Run("no router declared is unknown", func(t *testing.T) {
		top := testTopology()
		top.Routers = nil
		assertVerdict(t, Red(top, zoneLoss("z1", "db-1")), "RED-003", VerdictUnknown)
	})

	t.Run("router only in the lost zone fails RED-003", func(t *testing.T) {
		top := testTopology()
		top.Routers[0].Instances = map[string]int{"z1": 1}
		fs := Red(top, zoneLoss("z1", "db-1"))
		assertVerdict(t, fs, "RED-003", VerdictFail)
	})

	t.Run("component instance loss fails RED-003", func(t *testing.T) {
		top := testTopology()
		// Compound case: primary lost and both pgbouncer instances down.
		fs := Red(top, scenario.Case{
			Scenario:    "zone-loss",
			Label:       "z1+pgbouncer",
			Zones:       []string{"z1"},
			Nodes:       []string{"db-1"},
			Components:  []string{"pgbouncer/pgb/z1", "pgbouncer/pgb/z2"},
			PrimaryLost: true,
		})
		assertVerdict(t, fs, "RED-003", VerdictFail)
	})
}

func TestRep(t *testing.T) {
	t.Run("rep002 commit levels", func(t *testing.T) {
		cases := []struct {
			commit topology.SynchronousCommit
			want   string
		}{
			{topology.CommitOn, VerdictPass},
			{topology.CommitRemoteApply, VerdictPass},
			{topology.CommitLocal, VerdictFail},
			{topology.CommitOff, VerdictFail},
			{topology.SynchronousCommit("bogus"), VerdictUnknown},
		}
		for _, tc := range cases {
			top := testTopology()
			top.Replication.SynchronousCommit = tc.commit
			fs := Rep(top, zoneLoss("z1", "db-1"))
			assertVerdict(t, fs, "REP-002", tc.want)
		}
	})

	t.Run("remote_write carries the REP-003 caveat", func(t *testing.T) {
		top := testTopology()
		top.Replication.SynchronousCommit = topology.CommitRemoteWrite
		fs := Rep(top, zoneLoss("z1", "db-1"))
		f := find(fs, "REP-002")
		if f.Caveat == "" || !strings.Contains(f.Caveat, "REP-003") {
			t.Fatalf("REP-002 caveat = %q", f.Caveat)
		}
	})

	t.Run("undeclared sync set cannot prove RPO 0", func(t *testing.T) {
		top := testTopology()
		top.Replication.SyncStandbyNames = topology.SyncStandbyNames{}
		fs := Rep(top, zoneLoss("z1", "db-1"))
		assertVerdict(t, fs, "REP-001", VerdictUnknown)
	})

	t.Run("satisfiable clause passes", func(t *testing.T) {
		top := testTopology()
		assertVerdict(t, Rep(top, zoneLoss("z1", "db-1")), "REP-001", VerdictPass)
	})

	t.Run("strict mode stalls when the clause is unsatisfiable", func(t *testing.T) {
		top := testTopology()
		// db-2 shares the primary's zone: losing z1 loses the clause's 2nd member.
		top.Nodes[1].Zone = "z1"
		top.Replication.SynchronousModeStrict = true
		top.Replication.SyncStandbyNames = topology.SyncStandbyNames{
			Mode: topology.SyncNamesQuorum, Count: 2, Members: []string{"db-2", "db-3"},
		}
		fs := Rep(top, scenario.Case{
			Scenario: "zone-loss", Label: "z1",
			Zones: []string{"z1"}, Nodes: []string{"db-1", "db-2"}, PrimaryLost: true,
		})
		assertVerdict(t, fs, "REP-001", VerdictFail)
		if !strings.Contains(find(fs, "REP-001").Detail, "writes stall") {
			t.Fatalf("detail = %q", find(fs, "REP-001").Detail)
		}
	})

	t.Run("non-strict degrades to async when the clause is unsatisfiable", func(t *testing.T) {
		top := testTopology()
		top.Nodes[1].Zone = "z1"
		top.Replication.SyncStandbyNames = topology.SyncStandbyNames{
			Mode: topology.SyncNamesQuorum, Count: 2, Members: []string{"db-2", "db-3"},
		}
		fs := Rep(top, scenario.Case{
			Scenario: "zone-loss", Label: "z1",
			Zones: []string{"z1"}, Nodes: []string{"db-1", "db-2"}, PrimaryLost: true,
		})
		f := find(fs, "REP-001")
		if f.Verdict != VerdictFail || !strings.Contains(f.Detail, "RPO 0 no longer guaranteed") {
			t.Fatalf("REP-001 = %+v", f)
		}
	})

	t.Run("priority mode: first candidate must survive", func(t *testing.T) {
		top := testTopology()
		top.Replication.SyncStandbyNames = topology.SyncStandbyNames{
			Mode: topology.SyncNamesPriority, Count: 1, Members: []string{"db-2", "db-3"},
		}
		assertVerdict(t, Rep(top, zoneLoss("z2", "db-2")), "REP-004", VerdictFail)
		assertVerdict(t, Rep(top, zoneLoss("z3", "db-3")), "REP-004", VerdictPass)
	})

	t.Run("primary survives passes REP-001", func(t *testing.T) {
		top := testTopology()
		assertVerdict(t, Rep(top, zoneLoss("z2", "db-2")), "REP-001", VerdictPass)
	})
}

func TestFo(t *testing.T) {
	t.Run("no failover rules without a primary loss", func(t *testing.T) {
		top := testTopology()
		if fs := Fo(top, zoneLoss("z2", "db-2")); len(fs) != 0 {
			t.Fatalf("Fo with surviving primary = %+v", fs)
		}
	})

	t.Run("lag guard is unknown", func(t *testing.T) {
		top := testTopology()
		top.Failover.MaxLagOnFailover = 30 * time.Second
		assertVerdict(t, Fo(top, zoneLoss("z1", "db-1")), "FO-001", VerdictUnknown)
	})

	t.Run("no lag guard is an info pass", func(t *testing.T) {
		top := testTopology()
		fs := Fo(top, zoneLoss("z1", "db-1"))
		f := find(fs, "FO-001")
		if f.Verdict != VerdictPass || !f.Info {
			t.Fatalf("FO-001 = %+v", f)
		}
	})

	t.Run("nofailover tag is an info pass", func(t *testing.T) {
		top := testTopology()
		top.Nodes[1].Tags = map[string]bool{"nofailover": true}
		fs := Fo(top, zoneLoss("z1", "db-1"))
		f := find(fs, "FO-002")
		if f.Verdict != VerdictPass || !f.Info || !strings.Contains(f.Detail, "nofailover") {
			t.Fatalf("FO-002 = %+v", f)
		}
	})

	t.Run("bound is ttl + loop_wait + promotion + reroute", func(t *testing.T) {
		top := testTopology()
		// 30s + 10s + 4s + (3*1s + 0s) = 47s
		fs := Fo(top, zoneLoss("z1", "db-1"))
		f := find(fs, "FO-003")
		if f.Verdict != VerdictUnknown {
			t.Fatalf("FO-003 = %+v", f)
		}
		if want := 47 * time.Second; f.Value != want {
			t.Fatalf("FO-003 Value = %s, want %s", f.Value, want)
		}
	})

	t.Run("bound without routers omits reroute", func(t *testing.T) {
		top := testTopology()
		top.Routers = nil
		fs := Fo(top, zoneLoss("z1", "db-1"))
		f := find(fs, "FO-003")
		if want := 44 * time.Second; f.Value != want {
			t.Fatalf("FO-003 Value = %s, want %s", f.Value, want)
		}
	})

	t.Run("failsafe mode is informational", func(t *testing.T) {
		top := testTopology()
		fs := Fo(top, zoneLoss("z1", "db-1"))
		f := find(fs, "FO-004")
		if f == nil || !f.Info {
			t.Fatalf("FO-004 = %+v", f)
		}
	})
}

func TestRt(t *testing.T) {
	t.Run("no router, no finding", func(t *testing.T) {
		top := testTopology()
		top.Routers = nil
		if fs := Rt(top, zoneLoss("z1", "db-1")); len(fs) != 0 {
			t.Fatalf("Rt = %+v", fs)
		}
	})

	t.Run("no primary loss, no finding", func(t *testing.T) {
		top := testTopology()
		if fs := Rt(top, zoneLoss("z2", "db-2")); len(fs) != 0 {
			t.Fatalf("Rt = %+v", fs)
		}
	})

	t.Run("reroute time is fallCount * hc + dns_ttl", func(t *testing.T) {
		top := testTopology()
		top.Routers[0].DNSTTL = 15 * time.Second
		fs := Rt(top, zoneLoss("z1", "db-1"))
		if len(fs) != 1 || fs[0].Rule != "RT-001" {
			t.Fatalf("Rt = %+v", fs)
		}
		if want := 18 * time.Second; fs[0].Value != want {
			t.Fatalf("RT-001 Value = %s, want %s", fs[0].Value, want)
		}
	})
}

func TestCatalog(t *testing.T) {
	ids := Rules()
	if len(ids) != 13 {
		t.Fatalf("catalog size = %d, want 13: %v", len(ids), ids)
	}
	for _, id := range ids {
		if s := Strength(id); s != "proven" && s != "estimated" {
			t.Fatalf("Strength(%s) = %q", id, s)
		}
	}
	if got := Strength("FO-003"); got != "estimated" {
		t.Fatalf("Strength(FO-003) = %q, want estimated", got)
	}
	if got := Strength("NOPE-999"); got != "estimated" {
		t.Fatalf("Strength(unknown rule) = %q, want estimated", got)
	}
}
