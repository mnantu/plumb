// Package topology defines the cluster topology model that the pg-resilience
// rules reason about. A Topology is a pure data structure: a set of nodes
// placed in failure domains, a replication configuration, a failover
// configuration, a consensus (etcd) member set, and the routers on the write
// path. It carries no I/O — discovery (M2+) or a declared policy (M1) both
// produce one, and the scenario/analyze/evaluate stages consume one.
package topology

import (
	"sort"
	"strings"
	"time"
)

// Role is a node's role in the Postgres cluster.
type Role string

const (
	// RolePrimary is the node currently accepting writes.
	RolePrimary Role = "primary"
	// RoleStandby is a synchronous or asynchronous standby.
	RoleStandby Role = "standby"
)

// Node is a single Postgres instance.
type Node struct {
	Name string
	Zone string
	Role Role
	// Tags carries Patroni member tags such as nofailover and nosync.
	// A tag is present when Tags[tag] is true.
	Tags map[string]bool
}

// HasTag reports whether the node carries the given tag.
func (n Node) HasTag(tag string) bool {
	return n.Tags != nil && n.Tags[tag]
}

// SynchronousCommit is a Postgres synchronous_commit level, ordered weakest to
// strongest: off < local < remote_write < remote_apply < on.
type SynchronousCommit string

const (
	CommitOff         SynchronousCommit = "off"
	CommitLocal       SynchronousCommit = "local"
	CommitRemoteWrite SynchronousCommit = "remote_write"
	CommitRemoteApply SynchronousCommit = "remote_apply"
	CommitOn          SynchronousCommit = "on"
)

// CommitRank orders synchronous_commit levels weakest (0) to strongest.
func CommitRank(c SynchronousCommit) int {
	switch c {
	case CommitOff:
		return 0
	case CommitLocal:
		return 1
	case CommitRemoteWrite:
		return 2
	case CommitRemoteApply:
		return 3
	case CommitOn:
		return 4
	default:
		return -1
	}
}

// SupportsRPO0 reports whether the commit level can guarantee RPO 0 when a
// synchronous standby survives: on, remote_apply and remote_write all require
// the standby to have the commit before the client is acknowledged (remote_write
// and remote_apply with the caveat that a crash may lose un-flushed WAL).
func (c SynchronousCommit) SupportsRPO0() bool {
	return CommitRank(c) >= CommitRank(CommitRemoteWrite)
}

// RPO0Caveat returns a non-empty caveat when the level guarantees RPO 0 only
// with a crash-consistency caveat (remote_write / remote_apply).
func (c SynchronousCommit) RPO0Caveat() string {
	switch c {
	case CommitRemoteWrite:
		return "remote_write: a standby crash may lose un-flushed WAL"
	case CommitRemoteApply:
		return "remote_apply: acked before the standby has applied the commit"
	default:
		return ""
	}
}

// SyncNamesMode is the mode of a synchronous_standby_names clause.
type SyncNamesMode string

const (
	// SyncNamesQuorum is "ANY n (...)" — any n of the listed standbys.
	SyncNamesQuorum SyncNamesMode = "quorum"
	// SyncNamesPriority is "FIRST n (...)" — the first n in priority order.
	SyncNamesPriority SyncNamesMode = "priority"
)

// SyncStandbyNames captures the effective synchronous_standby_names clause.
type SyncStandbyNames struct {
	Mode  SyncNamesMode
	Count int
	// Members is the explicit standby list. An empty or ["*"] list means all
	// eligible standbys are candidates.
	Members []string
}

// ReplicationConfig is the replication-relevant configuration of the cluster.
type ReplicationConfig struct {
	SynchronousCommit     SynchronousCommit
	SyncStandbyNames      SyncStandbyNames
	SynchronousMode       bool // Patroni synchronous_mode (on/off)
	SynchronousModeStrict bool // Patroni synchronous_mode_strict
}

// FailoverConfig is the failover-relevant configuration (Patroni in M1).
type FailoverConfig struct {
	// TTL is the leader TTL: how long a member tolerates an unreachable
	// DCS before considering itself leaderless.
	TTL time.Duration
	// LoopWait is the Patroni control-loop interval.
	LoopWait time.Duration
	// RetryTimeout bounds how long a single DCS operation may take.
	RetryTimeout time.Duration
	// MaxLagOnFailover refuses to promote a standby lagging more than this.
	// Zero means no limit.
	MaxLagOnFailover time.Duration
	// FailsafeMode lets Patroni promote a leader on DCS loss (best effort).
	FailsafeMode bool
}

// ConsensusMember is one etcd (DCS) voter.
type ConsensusMember struct {
	Name string
	Zone string
}

// Router is one component on the write path (e.g. pgbouncer) placed across
// zones, with the failover timing that bounds how fast it re-points.
type Router struct {
	Name string
	Kind string
	// Instances maps zone -> instance count.
	Instances map[string]int
	// HealthCheckInterval is how often the router re-checks health.
	HealthCheckInterval time.Duration
	// DNSTTL is the TTL of the DNS record clients use to find the router.
	DNSTTL time.Duration
}

// PrimaryPlacement controls how zone-loss cases are evaluated with respect to
// where the primary currently sits.
type PrimaryPlacement string

const (
	// PrimaryAny is the conservative default: a zone-loss case is evaluated
	// as if the primary were in the lost zone.
	PrimaryAny PrimaryPlacement = "any"
	// PrimaryCurrent evaluates the primary at its declared/current node.
	PrimaryCurrent PrimaryPlacement = "current"
)

// Topology is the declared cluster under analysis. All facts in M1 are
// declared; discovery (M2+) will fill the same shape with provenance.
type Topology struct {
	Name             string
	FailoverManager  string
	PrimaryPlacement PrimaryPlacement
	Nodes            []Node
	Replication      ReplicationConfig
	Failover         FailoverConfig
	Consensus        []ConsensusMember
	Routers          []Router
}

// Zones returns the sorted unique set of zones across nodes, consensus
// members, and routers.
func (t Topology) Zones() []string {
	set := map[string]struct{}{}
	for _, n := range t.Nodes {
		if n.Zone != "" {
			set[n.Zone] = struct{}{}
		}
	}
	for _, c := range t.Consensus {
		if c.Zone != "" {
			set[c.Zone] = struct{}{}
		}
	}
	for _, r := range t.Routers {
		for z := range r.Instances {
			set[z] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for z := range set {
		out = append(out, z)
	}
	sort.Strings(out)
	return out
}

// NodeNames returns the sorted list of node names.
func (t Topology) NodeNames() []string {
	out := make([]string, 0, len(t.Nodes))
	for _, n := range t.Nodes {
		out = append(out, n.Name)
	}
	sort.Strings(out)
	return out
}

// FindNode returns the node with the given name, or (zero, false).
func (t Topology) FindNode(name string) (Node, bool) {
	for _, n := range t.Nodes {
		if n.Name == name {
			return n, true
		}
	}
	return Node{}, false
}

// Primary returns the node whose role is primary.
func (t Topology) Primary() (Node, bool) {
	for _, n := range t.Nodes {
		if n.Role == RolePrimary {
			return n, true
		}
	}
	return Node{}, false
}

// Standbys returns all standby nodes.
func (t Topology) Standbys() []Node {
	out := make([]Node, 0, len(t.Nodes))
	for _, n := range t.Nodes {
		if n.Role == RoleStandby {
			out = append(out, n)
		}
	}
	return out
}

// PromotableStandbys returns standbys that may be promoted: standbys without
// the nofailover tag.
func (t Topology) PromotableStandbys() []Node {
	out := make([]Node, 0, len(t.Nodes))
	for _, n := range t.Nodes {
		if n.Role == RoleStandby && !n.HasTag("nofailover") {
			out = append(out, n)
		}
	}
	return out
}

// NodesInZone returns nodes whose zone is z.
func (t Topology) NodesInZone(z string) []Node {
	out := make([]Node, 0)
	for _, n := range t.Nodes {
		if n.Zone == z {
			out = append(out, n)
		}
	}
	return out
}

// ConsensusInZone returns consensus members whose zone is z.
func (t Topology) ConsensusInZone(z string) []ConsensusMember {
	out := make([]ConsensusMember, 0)
	for _, c := range t.Consensus {
		if c.Zone == z {
			out = append(out, c)
		}
	}
	return out
}

// quorumNeeded is the minimum number of etcd members required for a quorum.
func (t Topology) quorumNeeded() int {
	n := len(t.Consensus)
	return n/2 + 1
}

// QuorumSurvives reports whether a quorum of etcd members survives the loss of
// the given zones. A quorum of n is floor(n/2)+1 members.
func (t Topology) QuorumSurvives(lostZones []string) bool {
	if len(t.Consensus) == 0 {
		// No consensus requirement declared (e.g. a non-etcd DCS); don't fail
		// the case on quorum grounds.
		return true
	}
	lost := toSet(lostZones)
	survivors := 0
	for _, c := range t.Consensus {
		if _, ok := lost[c.Zone]; !ok {
			survivors++
		}
	}
	return survivors >= t.quorumNeeded()
}

// RouterInstancesInZone returns the total router instances in zone z across
// all routers.
func (t Topology) RouterInstancesInZone(z string) int {
	total := 0
	for _, r := range t.Routers {
		total += r.Instances[z]
	}
	return total
}

// SyncStandbyCount returns how many standbys are eligible as synchronous
// standbys (role standby, not tagged nosync).
func (t Topology) SyncEligibleStandbys() []Node {
	out := make([]Node, 0, len(t.Nodes))
	for _, n := range t.Nodes {
		if n.Role == RoleStandby && !n.HasTag("nosync") {
			out = append(out, n)
		}
	}
	return out
}

func toSet(vs []string) map[string]struct{} {
	m := make(map[string]struct{}, len(vs))
	for _, v := range vs {
		m[v] = struct{}{}
	}
	return m
}

// String returns a compact, human-readable description of the topology, used
// in reports and debug logs.
func (t Topology) String() string {
	var b strings.Builder
	b.WriteString(t.Name)
	b.WriteString(" (")
	b.WriteString(strings.Join(t.Zones(), ", "))
	b.WriteString("): ")
	b.WriteString(strings.Join(t.NodeNames(), ", "))
	return b.String()
}
