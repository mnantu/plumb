// Package config parses, validates, and normalizes plumb policy files.
//
// A policy is a YAML document with the shared plumb envelope (apiVersion,
// kind, metadata, ...) plus kind-specific sections. For pg-resilience the
// kind is ResiliencePolicy (apiVersion plumb/v1alpha1).
//
// Parsing is a pipeline of three ordered layers (docs/conventions.md §1):
//
//  1. syntactic — the file parses as YAML; errors carry line and column.
//  2. schema    — JSON Schema constraints (types, enums, required fields,
//     durations). The canonical schema is printed by `pg-resilience schema`.
//  3. semantic  — Go checks that only the tool can know: cross-field
//     references, credential hygiene, selector/domain consistency.
//
// M1 is declared-only: `cluster.declared` carries the topology the rules
// reason about. Discovery (M2+) fills the same shape with provenance.
package config

import (
	"fmt"
	"strings"
	"time"
)

const (
	// APIVersion is the shared plumb policy envelope version.
	APIVersion = "plumb/v1alpha1"
	// Kind is the pg-resilience policy kind.
	Kind = "ResiliencePolicy"
)

// Policy is the typed ResiliencePolicy document.
type Policy struct {
	APIVersion string      `yaml:"apiVersion"`
	Kind       string      `yaml:"kind"`
	Metadata   Metadata    `yaml:"metadata"`
	Cluster    Cluster     `yaml:"cluster"`
	Scenarios  []Scenario  `yaml:"scenarios"`
	Objectives []Objective `yaml:"objectives"`

	// The sections below are consumed by later milestones (M2 monitor,
	// M3 drill). M1 validates their shape and the cross-field rules they
	// participate in (e.g. the rpo-0s + percentile warning), but does not
	// act on them.
	Evidence Evidence `yaml:"evidence,omitempty"`
	Drills   Drills   `yaml:"drills,omitempty"`
	Report   Report   `yaml:"report,omitempty"`
	Limits   Limits   `yaml:"limits,omitempty"`
}

// Metadata identifies the cluster this policy is about.
type Metadata struct {
	Name        string `yaml:"name"`
	Environment string `yaml:"environment,omitempty"`
}

// Cluster is the cluster-under-analysis section.
type Cluster struct {
	// FailoverManager names the component that performs failover. M1
	// supports patroni; others arrive later.
	FailoverManager string `yaml:"failover_manager,omitempty"`

	// Discover declares how M2+ finds the live topology. M1 accepts the
	// section for shape validation (and credential hygiene) but does not
	// connect.
	Discover       *Discover       `yaml:"discover,omitempty"`
	FailureDomains *FailureDomains `yaml:"failure_domains,omitempty"`

	// ExtraComponents are components discovery cannot see (e.g. pgbouncer
	// fronting the cluster). They are informational in M1.
	ExtraComponents []ExtraComponent `yaml:"extra_components,omitempty"`

	// PrimaryPlacement controls how zone-loss cases are evaluated with
	// respect to where the primary currently sits:
	//   - "any" (default, conservative): every zone-loss case is evaluated
	//     as if the primary were in the lost zone.
	//   - "current": the primary is evaluated at its declared node.
	PrimaryPlacement string `yaml:"primary_placement,omitempty"`

	// Declared is the M1 declared topology: nodes and zones, the etcd
	// voters, the replication (write-route) configuration, the failover
	// timing, and the routers on the write path.
	Declared *Declared `yaml:"declared,omitempty"`
}

// Declared is a complete, explicit description of the cluster topology, for
// policies that do not (yet) rely on discovery. Every field is optional
// except nodes; the rules treat an absent optional block as "not declared"
// (e.g. no etcd declared means RED-002 does not apply).
type Declared struct {
	Nodes       []DeclaredNode    `yaml:"nodes"`
	Replication *Replication      `yaml:"replication,omitempty"`
	Failover    *Failover         `yaml:"failover,omitempty"`
	Consensus   []ConsensusMember `yaml:"consensus,omitempty"`
	Routers     []Router          `yaml:"routers,omitempty"`
}

// DeclaredNode is one Postgres instance: where it sits and what role it
// plays.
type DeclaredNode struct {
	Name string `yaml:"name"`
	Zone string `yaml:"zone"`
	Role string `yaml:"role"` // primary | standby
	// Tags are Patroni member tags, e.g. nofailover, nosync.
	Tags []string `yaml:"tags,omitempty"`
}

// Replication is the replication (write-route) configuration.
type Replication struct {
	// SynchronousCommit is the effective synchronous_commit level:
	// off | local | remote_write | remote_apply | on. Default: local
	// (the Postgres default).
	SynchronousCommit string `yaml:"synchronous_commit,omitempty"`

	// SyncStandbyNames is the synchronous_standby_names clause:
	// quorum (ANY n) or priority (FIRST n) over an optional member list.
	// Absent means no synchronous standbys (pure async replication).
	SyncStandbyNames *SyncStandbyNames `yaml:"synchronous_standby_names,omitempty"`

	// SynchronousMode is Patroni's synchronous_mode toggle.
	SynchronousMode *Bool `yaml:"synchronous_mode,omitempty"`
	// SynchronousModeStrict is Patroni's synchronous_mode_strict: when on,
	// the primary's writes stall instead of degrading to async if no
	// synchronous standby is available.
	SynchronousModeStrict *Bool `yaml:"synchronous_mode_strict,omitempty"`
}

// SyncStandbyNames is a synchronous_standby_names clause.
type SyncStandbyNames struct {
	Mode  string `yaml:"mode"` // quorum (ANY n) | priority (FIRST n)
	Count int    `yaml:"count"`

	// Members is the explicit standby list in priority order. Empty means
	// all eligible standbys (role standby, not tagged nosync) are
	// candidates.
	Members []string `yaml:"members,omitempty"`
}

// Failover is the failover-relevant timing configuration (Patroni).
type Failover struct {
	// TTL is the leader TTL: how long a member tolerates an unreachable
	// DCS before considering itself leaderless.
	TTL Duration `yaml:"ttl"`
	// LoopWait is the Patroni control-loop interval.
	LoopWait Duration `yaml:"loop_wait"`

	// RetryTimeout bounds a single DCS operation. Default: 10s (Patroni
	// default).
	RetryTimeout Duration `yaml:"retry_timeout,omitempty"`
	// MaxLagOnFailover refuses to promote a standby lagging more than
	// this. Zero means no limit.
	MaxLagOnFailover Duration `yaml:"max_lag_on_failover,omitempty"`
	// FailsafeMode lets Patroni promote on DCS loss (best effort).
	FailsafeMode *Bool `yaml:"failsafe_mode,omitempty"`
}

// ConsensusMember is one etcd (DCS) voter.
type ConsensusMember struct {
	Name string `yaml:"name"`
	Zone string `yaml:"zone"`
}

// Router is one component on the write path (e.g. pgbouncer), with the
// failover timing that bounds how fast it re-points.
type Router struct {
	Name           string         `yaml:"name"`
	Kind           string         `yaml:"kind"`
	Instances      map[string]int `yaml:"instances"` // zone -> instance count
	FailoverTiming FailoverTiming `yaml:"failover_timing"`
}

// FailoverTiming is the re-pointing timing of a router.
type FailoverTiming struct {
	HealthCheckInterval Duration `yaml:"health_check_interval"`
	DNSTTL              Duration `yaml:"dns_ttl"`
}

// Scenario is a named failure scenario: one or more loss selectors.
type Scenario struct {
	Name string `yaml:"name"`
	Lose Lose   `yaml:"lose"`
}

// Lose is a single loss selector or an ordered list of them. The list form
// expresses compound scenarios (e.g. a zone plus one extra replica).
//
// Lose decodes from a YAML mapping or a YAML sequence of mappings, so it
// implements an AST-based unmarshaler (a plain interface{} unmarshaler
// would decode nested mappings to map[string]any).
type Lose struct {
	Selectors []Selector
}

// Selector names what a scenario loses. Exactly one of Zone, Node, or
// Component must be set; Count is how many instances (default 1).
//
// Selector values:
//   - zone: any | <zone name>
//   - node: primary | replica | any | <node name>
//   - component: <kind> (e.g. router, etcd)
type Selector struct {
	Zone      string `yaml:"zone,omitempty"`
	Node      string `yaml:"node,omitempty"`
	Component string `yaml:"component,omitempty"`
	Count     int    `yaml:"count,omitempty"`
}

// Kind reports which dimension the selector addresses.
func (s Selector) Kind() string {
	switch {
	case s.Zone != "":
		return "zone"
	case s.Node != "":
		return "node"
	case s.Component != "":
		return "component"
	default:
		return ""
	}
}

// Objective binds a scenario to RPO and/or RTO targets. Either target may be
// the keyword "derive" (report the tightest value instead of checking one).
type Objective struct {
	Scenario string `yaml:"scenario"`
	RPO      Value  `yaml:"rpo"`
	RTO      Value  `yaml:"rto"`
}

// Evidence configures how later milestones gather evidence. M1 validates the
// shape and uses Statistic for the rpo-0s + percentile warning.
type Evidence struct {
	ReplicationLag ReplicationLagEvidence `yaml:"replication_lag,omitempty"`
	Drills         EvidenceDrills         `yaml:"drills,omitempty"`
}

// ReplicationLagEvidence configures the lag monitor (M2).
type ReplicationLagEvidence struct {
	Method string `yaml:"method,omitempty"` // lsn_timeline | heartbeat_table
	// SampleInterval is the monitor sampling interval. Default: 250ms.
	SampleInterval Duration `yaml:"sample_interval,omitempty"`
	// Window is the evidence window over which the statistic applies.
	// Default: 14d.
	Window Duration `yaml:"window,omitempty"`
	// Statistic is max | p99 | p999. Default: max.
	Statistic string `yaml:"statistic,omitempty"`
}

// EvidenceDrills configures drill evidence validity.
type EvidenceDrills struct {
	MaxAge Duration `yaml:"max_age,omitempty"`
	// MinLoad is the minimum drill load, e.g. "0.8x_peak".
	MinLoad string `yaml:"min_load,omitempty"`
	// InvalidatedBy lists the fingerprint categories that invalidate stored
	// drill evidence: topology, failover_config, replication_config,
	// router_config.
	InvalidatedBy []string `yaml:"invalidated_by,omitempty"`
}

// Drills configures fault injection (M3+).
type Drills struct {
	AllowedEnvironments []string      `yaml:"allowed_environments,omitempty"`
	Injector            string        `yaml:"injector,omitempty"` // docker | ssh | kubernetes | aws_fis
	Load                DrillsLoad    `yaml:"load,omitempty"`
	AbortIf             DrillsAbortIf `yaml:"abort_if,omitempty"`
}

// DrillsLoad configures the drill's write load.
type DrillsLoad struct {
	Workers    int    `yaml:"workers,omitempty"`
	TargetRate string `yaml:"target_rate,omitempty"` // peak | <n>/s
	// WritePath is the same route the application uses. It must not be the
	// monitoring DSN.
	WritePath string       `yaml:"write_path,omitempty"`
	Client    DrillsClient `yaml:"client,omitempty"`
}

// DrillsClient configures the drill client's connection behaviour.
type DrillsClient struct {
	ConnectTimeout Duration `yaml:"connect_timeout,omitempty"`
	RetryBackoff   Duration `yaml:"retry_backoff,omitempty"`
}

// DrillsAbortIf are the abort conditions for a drill.
type DrillsAbortIf struct {
	MaxDuration             Duration `yaml:"max_duration,omitempty"`
	PreflightReplicaLagOver Duration `yaml:"preflight_replica_lag_over,omitempty"`
	NoBackupWithin          Duration `yaml:"no_backup_within,omitempty"`
}

// Report controls how results are surfaced.
type Report struct {
	// UnknownIs controls the exit code of an all-unknown run: fail (exit 1),
	// warn (exit 2), or pass (exit 0). Default: fail.
	UnknownIs string `yaml:"unknown_is,omitempty"`
}

// Limits bounds the work a single run may do.
type Limits struct {
	// MaxCases caps scenario expansion. Default: 500. Exceeding the cap
	// fails the run with a clear message rather than truncating silently.
	MaxCases int `yaml:"max_cases,omitempty"`
}

// Discover describes how M2+ discovers the live topology. M1 validates the
// shape and credential hygiene only.
type Discover struct {
	Postgres   *DiscoverPostgres `yaml:"postgres,omitempty"`
	Patroni    *DiscoverPatroni  `yaml:"patroni,omitempty"`
	Etcd       *DiscoverEtcd     `yaml:"etcd,omitempty"`
	Kubernetes *DiscoverK8s      `yaml:"kubernetes,omitempty"`
}

// DiscoverPostgres is the monitoring connection (least-privilege role).
type DiscoverPostgres struct {
	DSN string `yaml:"dsn"`
}

// DiscoverPatroni lists the Patroni HTTP endpoints.
type DiscoverPatroni struct {
	Endpoints []string `yaml:"endpoints"`
}

// DiscoverEtcd lists the etcd endpoints.
type DiscoverEtcd struct {
	Endpoints []string `yaml:"endpoints"`
}

// DiscoverK8s toggles Kubernetes discovery.
type DiscoverK8s struct {
	Enabled *Bool `yaml:"enabled"`
}

// FailureDomains declares how nodes map to failure domains.
type FailureDomains struct {
	Zone ZoneFailureDomain `yaml:"zone"`
}

// ZoneFailureDomain declares the zone domain.
type ZoneFailureDomain struct {
	From string `yaml:"from"` // static | node_label
	// Map is node -> zone, used when From is "static".
	Map map[string]string `yaml:"map,omitempty"`
	// Label is the node label holding the zone, used when From is
	// "node_label".
	Label string `yaml:"label,omitempty"`
}

// ExtraComponent is a component discovery cannot see.
type ExtraComponent struct {
	Name           string          `yaml:"name"`
	Kind           string          `yaml:"kind,omitempty"`
	Instances      map[string]int  `yaml:"instances,omitempty"`
	FailoverTiming *FailoverTiming `yaml:"failover_timing,omitempty"`
}

// Bool is a YAML boolean that also accepts the YAML 1.2 words on/off and
// yes/no, because operators write `synchronous_mode: on` the way they would
// in a Patroni config.
type Bool struct {
	V   bool
	Raw string
}

// UnmarshalYAML decodes a YAML scalar into a Bool.
func (b *Bool) UnmarshalYAML(data []byte) error {
	s, ok := scalarString(data)
	if !ok {
		return fmt.Errorf("boolean must be true/false (or on/off), not %q", data)
	}
	switch strings.ToLower(s) {
	case "true", "on", "yes", "1":
		b.V = true
	case "false", "off", "no", "0":
		b.V = false
	default:
		return fmt.Errorf("boolean must be true/false (or on/off), got %q", s)
	}
	b.Raw = s
	return nil
}

// defaults applied by (*Policy).normalize.
const (
	defaultFailoverManager   = "patroni"
	defaultPrimaryPlacement  = "any"
	defaultSynchronousCommit = "local"          // Postgres default
	defaultRetryTimeout      = 10 * time.Second // Patroni default
	defaultSampleInterval    = 250 * time.Millisecond
	defaultEvidenceWindow    = 14 * 24 * time.Hour
	defaultStatistic         = "max"
	defaultUnknownIs         = "fail"
	defaultMaxCases          = 500
)

// normalize fills documented defaults so downstream stages can rely on
// complete values. It never overrides an explicit zero, because zero is a
// meaningful value in this schema (e.g. rpo: 0s, dns_ttl: 0s).
func (p *Policy) normalize() {
	if p.Cluster.FailoverManager == "" {
		p.Cluster.FailoverManager = defaultFailoverManager
	}
	if p.Cluster.PrimaryPlacement == "" {
		p.Cluster.PrimaryPlacement = defaultPrimaryPlacement
	}
	for i := range p.Scenarios {
		for j := range p.Scenarios[i].Lose.Selectors {
			if p.Scenarios[i].Lose.Selectors[j].Count == 0 {
				p.Scenarios[i].Lose.Selectors[j].Count = 1
			}
		}
	}
	if p.Evidence.ReplicationLag.Method == "" {
		p.Evidence.ReplicationLag.Method = "lsn_timeline"
	}
	if !p.Evidence.ReplicationLag.SampleInterval.IsSet() {
		p.Evidence.ReplicationLag.SampleInterval = Duration{d: defaultSampleInterval, raw: "250ms"}
	}
	if !p.Evidence.ReplicationLag.Window.IsSet() {
		p.Evidence.ReplicationLag.Window = Duration{d: defaultEvidenceWindow, raw: "14d"}
	}
	if p.Evidence.ReplicationLag.Statistic == "" {
		p.Evidence.ReplicationLag.Statistic = defaultStatistic
	}
	if p.Report.UnknownIs == "" {
		p.Report.UnknownIs = defaultUnknownIs
	}
	if p.Limits.MaxCases <= 0 {
		p.Limits.MaxCases = defaultMaxCases
	}
	if d := p.Cluster.Declared; d != nil {
		if r := d.Replication; r != nil {
			if r.SynchronousCommit == "" {
				r.SynchronousCommit = defaultSynchronousCommit
			}
			if r.SynchronousMode == nil {
				r.SynchronousMode = &Bool{V: false, Raw: "false"}
			}
			if r.SynchronousModeStrict == nil {
				r.SynchronousModeStrict = &Bool{V: false, Raw: "false"}
			}
		}
		if f := d.Failover; f != nil {
			if !f.RetryTimeout.IsSet() {
				f.RetryTimeout = Duration{d: defaultRetryTimeout, raw: "10s"}
			}
			if f.FailsafeMode == nil {
				f.FailsafeMode = &Bool{V: false, Raw: "false"}
			}
		}
	}
}
