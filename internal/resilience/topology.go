// Package resilience implements the pg-resilience evaluation pipeline:
// declared policy → topology → scenario expansion → rule analysis → objective
// verdicts → report. M1 is fully offline: every input comes from the policy's
// declared section.
package resilience

import (
	"fmt"

	"github.com/mnantu/plumb/internal/config"
	"github.com/mnantu/plumb/internal/topology"
)

// FromPolicy builds the topology model from a policy's declared section.
// It fails on a declared section that names unknown nodes or malformed
// values; shape errors were already caught by schema/semantic validation.
func FromPolicy(p *config.Policy) (topology.Topology, error) {
	t := topology.Topology{
		Name:            p.Metadata.Name,
		FailoverManager: p.Cluster.FailoverManager,
	}

	switch p.Cluster.PrimaryPlacement {
	case "", "any":
		t.PrimaryPlacement = topology.PrimaryAny
	case "current":
		t.PrimaryPlacement = topology.PrimaryCurrent
	default:
		return t, fmt.Errorf("cluster.primary_placement: unknown value %q (want any or current)", p.Cluster.PrimaryPlacement)
	}

	// Postgres default when the policy says nothing: synchronous_commit
	// local. Kept out of the declared block so an absent replication
	// section degrades to pure async instead of an unset commit level.
	t.Replication.SynchronousCommit = topology.CommitLocal

	if d := p.Cluster.Declared; d != nil {
		for _, n := range d.Nodes {
			role := topology.RoleStandby
			if n.Role == "primary" {
				role = topology.RolePrimary
			}
			tags := make(map[string]bool, len(n.Tags))
			for _, tag := range n.Tags {
				tags[tag] = true
			}
			t.Nodes = append(t.Nodes, topology.Node{
				Name: n.Name,
				Zone: n.Zone,
				Role: role,
				Tags: tags,
			})
		}

		if r := d.Replication; r != nil {
			commit := topology.CommitLocal
			if r.SynchronousCommit != "" {
				commit = topology.SynchronousCommit(r.SynchronousCommit)
			}
			t.Replication.SynchronousCommit = commit
			if r.SyncStandbyNames != nil {
				var mode topology.SyncNamesMode
				switch r.SyncStandbyNames.Mode {
				case "quorum":
					mode = topology.SyncNamesQuorum
				case "priority":
					mode = topology.SyncNamesPriority
				default:
					return t, fmt.Errorf("cluster.declared.replication.synchronous_standby_names.mode: unknown value %q (want quorum or priority)", r.SyncStandbyNames.Mode)
				}
				t.Replication.SyncStandbyNames = topology.SyncStandbyNames{
					Mode:    mode,
					Count:   r.SyncStandbyNames.Count,
					Members: r.SyncStandbyNames.Members,
				}
			}
			if r.SynchronousMode != nil {
				t.Replication.SynchronousMode = r.SynchronousMode.V
			}
			if r.SynchronousModeStrict != nil {
				t.Replication.SynchronousModeStrict = r.SynchronousModeStrict.V
			}
		}

		if f := d.Failover; f != nil {
			t.Failover = topology.FailoverConfig{
				TTL:              f.TTL.DurationOf(),
				LoopWait:         f.LoopWait.DurationOf(),
				RetryTimeout:     f.RetryTimeout.DurationOf(),
				MaxLagOnFailover: f.MaxLagOnFailover.DurationOf(),
			}
			if f.FailsafeMode != nil {
				t.Failover.FailsafeMode = f.FailsafeMode.V
			}
		}

		for _, c := range d.Consensus {
			t.Consensus = append(t.Consensus, topology.ConsensusMember{Name: c.Name, Zone: c.Zone})
		}

		for _, r := range d.Routers {
			t.Routers = append(t.Routers, topology.Router{
				Name:                r.Name,
				Kind:                r.Kind,
				Instances:           r.Instances,
				HealthCheckInterval: r.FailoverTiming.HealthCheckInterval.DurationOf(),
				DNSTTL:              r.FailoverTiming.DNSTTL.DurationOf(),
			})
		}
	}

	return t, nil
}
