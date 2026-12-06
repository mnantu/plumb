# plumb — Toolbox Plan, starting with pg-resilience

> Design draft v0.4 · CLI release v0.1.0 · 2026-12-05

## 0. plumb: the toolbox

**plumb** is a separate repository for the DBaaS's PostgreSQL tooling. To plumb something is to check that it's true and to measure how deep it goes. Every tool in it does the same job: turn claims about a PostgreSQL cluster into evidence-backed verdicts.

- **Dependency rule:** the DBaaS imports plumb; plumb never imports the DBaaS. Every tool also works on clusters the DBaaS didn't create.
- **One repo, one Go module (`github.com/mnantu/plumb`), one binary per tool.** Separate binaries keep privileges minimal: a read-only deployment never contains fault-injection code.
- **Shared code only once two tools need it.** Packages stay in `internal/` until a second tool or the DBaaS imports them. See §6 for the layout.

### Tools and release status

| Binary | Answers | Status |
|---|---|---|
| `pg-resilience` | If this part fails, how much acknowledged data could we lose, and how long could writes be down? | v0.1.0 ships help, version information, and shell completion. Policy checks begin in M1. |
| `pg-restore-verify` | Can we actually restore to a point in time, how long does it take, and how much is lost? | Planned after M1, with its own plan. |

### Order of work

1. **Use Patroni and etcd across three zones as the first lab topology.** The DBaaS plan uses this as its baseline while it evaluates CloudNativePG.
2. **plumb foundations + pg-resilience M0–M1:** the lab and static checks.
3. **pg-restore-verify.** Replication copies a bad migration or an accidental `DELETE` to every standby; only a tested restore protects against that.
4. **pg-resilience M2–M6:** discovery, lag monitoring, drills and DBaaS integration.

If clusters already serve real users, restore verification moves to the front.

### Conventions for plumb tools

- **Config:** `apiVersion: plumb/v1alpha1` with a tool-specific `kind` (`ResiliencePolicy`, later `RestorePolicy`). Validation in three layers (syntax, schema, semantics) and a `schema` subcommand in every binary.
- **Reports.** The shared JSON envelope uses `reportVersion: "1alpha1"`, `tool`, `cluster`, `generatedAt`, and `results[]`. Each result carries a verdict (`pass`/`fail`/`unknown`), evidence strength, and evidence references. Text and Markdown renderers use the same results.
- **Exit codes:** `0` pass · `1` fail · `2` unknown only · `3` invalid config · `4` runtime error.
- **Evidence vocabulary:** `proven`, `measured`, `drilled`, `estimated` (see §4). Shared, so restore evidence and failover evidence can be combined later.
- **Credentials:** never inline. Use pgpass, `${ENV}` references or mounted secret files; redact them in all output.
- **Logging:** `log/slog`, JSON by default in non-interactive runs.
- **Lab.** M0 calls for one shared Compose lab in `lab/` for the tools' integration tests.

---

## 1. pg-resilience: purpose

pg-resilience is the first plumb tool. It answers one question for a PostgreSQL cluster:

> **If this part of our setup fails, how much acknowledged data could we lose, how long could writes be unavailable, and do we still meet our targets?**

The design calls for two evaluation modes:

- **check**: the team states targets (RPO/RTO per failure scenario). The tool reports pass, fail or unknown for each one, citing evidence.
- **assess**: the team states no targets. The tool reports the strongest commitments the evidence supports.

The output is always a statement of **which objectives the evidence supports, under which failure scenarios, and how strong that evidence is**. The tool does not compute uptime percentages; those need availability measured over time and are out of scope.

It is deterministic. It uses no ML or AI: a closed vocabulary of scenarios and metrics, a fixed rule catalog and documented evaluation semantics.

---

## 2. Scope

### v1 goals

1. Declarative policy file (YAML) describing cluster, scenarios, objectives and evidence rules.
2. Topology discovery from PostgreSQL, Patroni, etcd and (optionally) Kubernetes, merged with declared facts. Warn when declared facts and discovered facts disagree.
3. Static analysis that can **prove negatives** from configuration alone, for example "losing zone A leaves no etcd quorum, so failover cannot happen."
4. Read-only replication-lag measurement in commit-time seconds, stored as evidence.
5. Controlled failover drills: client-side acknowledged-write verification and client-perceived time to first successful write.
6. An evidence store, with evidence invalidated automatically when relevant config changes.
7. Reports as text, Markdown and JSON, with CI-friendly exit codes.
8. A Go library API so the DBaaS control plane can embed the engine.

### Non-goals for v1 (candidates for later)

- Uptime / availability percentages.
- Region loss and backup/PITR-based RPO. The model leaves room for these; they are planned for v2.
- Failover managers other than Patroni (CloudNativePG next, then pg_auto_failover and repmgr), behind an interface from day one.
- Logical replication, multi-primary setups and Citus.
- Automatic remediation. The tool reports; it never changes configuration.
- A web UI. JSON output feeds dashboards instead.

---

## 3. Tech stack

### Decision: **Go** (for the whole plumb toolbox)

The choice applies to every plumb tool, so they can share code and one build. Reasons, most important first:

1. **The ecosystem matches the problem.** Go has clients for etcd (`go.etcd.io/etcd/client/v3`) and Kubernetes (`client-go`), and fits the planned Prometheus and Toxiproxy integrations. The DBaaS design uses a Go API and worker, so its control plane can import the evaluation engine at M6.
2. **Measurement accuracy.** The drill load generator *is* the measuring instrument for RTO and RPO. It needs many concurrent writers, precise monotonic timestamps per acknowledged commit and no pauses that distort the numbers. Goroutines plus `time.Now()` (which carries a monotonic reading) do this naturally. CPython's GIL and GC pauses would make the instrument noisier, and you would end up fighting asyncio/multiprocessing to get the same result.
3. **One static binary.** The lag monitor and drill runner have to run *near* the cluster: in each zone, in a pod or on a bastion. A single static binary (or a distroless image of a few MB) without interpreter, virtualenv or dependency resolution is much easier to ship into customer and DBaaS environments.
4. **Long-running reliability.** `pg-resilience monitor` runs for weeks. Go gives predictable memory use, easy cancellation through `context` and low overhead.
5. **Types for the core model.** Topology, scenarios, evidence and verdicts form a type-heavy domain. Static types and exhaustive handling make the rule engine safer to refactor as the rule catalog grows.

Where Python would have won, so you know the tradeoff: faster prototyping, and Patroni itself is written in Python. That second point barely matters because you talk to Patroni through its REST API. The analysis in this tool is simple aggregation (max, percentiles, time over threshold), so pandas/numpy aren't needed.

### Libraries and tools

Cobra is the CLI's only direct Go dependency in v0.1.0. The database, discovery, evidence, and lab libraries below are planned additions. [Go module](go.mod)

| Concern | Choice | Notes |
|---|---|---|
| Language | Go 1.26 minimum, with CI on 1.26 and 1.27 | Support the current and previous Go release series. Use `log/slog` for structured logs. |
| PostgreSQL driver | `github.com/jackc/pgx/v5` | Supports pgpass and `pgxpool` |
| CLI | `github.com/spf13/cobra` v1.10.2 | Subcommands and shell completion |
| YAML | `github.com/goccy/go-yaml` | Line/column positions in error messages |
| Schema | JSON Schema generated from Go structs (`invopop/jsonschema`), validated with `santhosh-tekuri/jsonschema` | Publish the schema for editor autocomplete (yaml-language-server) |
| Patroni | `net/http` against the Patroni REST API (`/cluster`, `/config`, `/patroni`) | No SDK needed |
| etcd | `go.etcd.io/etcd/client/v3` | Member list and health only |
| Kubernetes (optional) | `k8s.io/client-go` | Node/pod zone labels and the k8s fault injector |
| Evidence store | SQLite via `modernc.org/sqlite` (pure Go, no cgo) | A Postgres backend later for the DBaaS |
| Metrics (monitor mode) | `prometheus/client_golang` | Exposes lag-in-seconds and verdict gauges |
| Lab/integration tests | Docker Compose + `testcontainers-go`, Toxiproxy for network faults | Patroni + etcd + PgBouncer/HAProxy across three simulated zones |
| Lint | golangci-lint v2.15.0 in CI | Standard linters plus `misspell` and `unconvert`. [Lint configuration](.golangci.yaml) |
| Release | GoReleaser v2 publishes binary archives and checksums to GitHub Releases on `v*` tags | Distroless images, SBOMs, and cosign signing are planned. [Release configuration](.goreleaser.yaml) |
| License | Apache-2.0 (if open source) | Common choice for infrastructure tooling |

---

## 4. Vocabulary

These terms are fixed and documented. Users choose thresholds; they never redefine meanings.

| Term | Meaning |
|---|---|
| **Failure domain** | A set of components that can fail together: zone, node, rack, region (v2). |
| **Component** | Anything on the write path: postgres node, consensus member (etcd), router (PgBouncer/HAProxy/DNS), storage volume. |
| **Scenario** | A named failure pattern, e.g. `lose: {zone: any}`. |
| **Case** | A concrete expansion of a scenario, e.g. `zone-loss[eu-west-1a]`. |
| **Objective** | A target attached to a scenario: `rpo`, `rto`. |
| **RPO** | Acknowledged writes lost, expressed in commit-time seconds: the age of the oldest acknowledged commit that does not survive. |
| **RTO** | Time from fault injection until a client using the application's write path completes a write. |
| **Evidence** | A timestamped observation tied to a config fingerprint: a static finding, a lag series or a drill result. |
| **Verdict** | `pass`, `fail` or `unknown`, plus the reason and the evidence references behind it. |
| **Evidence strength** | `proven` (follows from config), `measured` (observed metric), `drilled` (controlled failure) or `estimated` (computed bound that is not proof of a pass). |

Rule: an `estimated` value can produce a **fail** (for example, the lower bound already exceeds the target) but never a **pass**. A pass needs `proven`, `measured` or `drilled` evidence.

---

## 5. Policy file (`apiVersion: plumb/v1alpha1`, `kind: ResiliencePolicy`)

The `apiVersion` is shared across plumb; each tool has its own `kind`. Keep `v1alpha1` until the schema has survived real use; then freeze it as `v1` with conversion.

```yaml
apiVersion: plumb/v1alpha1
kind: ResiliencePolicy
metadata:
  name: orders-db
  environment: staging            # drills check this against drills.allowed_environments

cluster:
  failover_manager: patroni
  discover:
    postgres:
      dsn: postgres://pgr_monitor@orders-db-0.internal/postgres   # password via PGPASSFILE / env
    patroni:
      endpoints: [http://orders-db-0.internal:8008]
    etcd:
      endpoints: [https://etcd-0.internal:2379]
    kubernetes:
      enabled: false
  failure_domains:
    zone:
      from: static                # static | node_label
      map:
        orders-db-0: eu-west-1a
        orders-db-1: eu-west-1b
        orders-db-2: eu-west-1c
  extra_components:               # components that discovery can't see
    - name: pgbouncer
      kind: router
      instances: { eu-west-1a: 1, eu-west-1b: 1, eu-west-1c: 1 }
      failover_timing:
        health_check_interval: 2s
        dns_ttl: 0s
  primary_placement: any          # any (default, conservative) | current

scenarios:
  - name: zone-loss
    lose: { zone: any }
  - name: primary-crash
    lose: { node: primary }
  - name: zone-plus-replica
    lose: [ { zone: any }, { node: replica, count: 1 } ]

objectives:
  - scenario: zone-loss
    rpo: 5s
    rto: 2m
  - scenario: primary-crash
    rpo: 0s
    rto: 30s
  - scenario: zone-plus-replica
    rpo: derive                   # report only, no target
    rto: derive

evidence:
  replication_lag:
    method: lsn_timeline          # lsn_timeline (read-only, default) | heartbeat_table
    sample_interval: 250ms
    window: 14d
    statistic: max                # max | p99 | p999
  drills:
    max_age: 90d
    min_load: 0.8x_peak           # peak commit rate observed over evidence window
    invalidated_by: [topology, failover_config, replication_config, router_config]

drills:
  allowed_environments: [staging, lab]
  injector: docker                # docker | ssh | kubernetes | aws_fis (later)
  load:
    workers: 32
    target_rate: peak             # peak | <n>/s
    write_path: postgres://pgr_drill@pgbouncer.internal:6432/orders   # same path the app uses
    client:
      connect_timeout: 2s
      retry_backoff: 200ms
  abort_if:
    max_duration: 10m
    preflight_replica_lag_over: 10s
    no_backup_within: 24h

report:
  unknown_is: fail                # fail | warn | pass, controls exit code
```

### Validation, in layers

1. **Syntactic**: YAML parses; errors carry line and column.
2. **Schema**: JSON Schema (types, enums, required fields, durations).
3. **Semantic** (Go code): objectives reference existing scenarios; `lose` selectors refer to known domains; `rpo: 0s` with `statistic: p99` produces a warning, since a percentile can't prove zero; the drill write path isn't the monitoring DSN; credentials never appear inline (only `${ENV}` references or files).

---

## 6. Architecture

```
policy.yaml
   │
   ▼
[config] parse → schema → semantic validation → defaults
   │
   ▼
[discover] postgres / patroni / etcd / k8s ──► Topology (each fact carries provenance)
   │                         ▲
   │        declared facts ──┘  (conflicts → drift warnings)
   ▼
[scenario] expand scenarios → concrete cases (sets of failed components)
   │
   ▼
[analyze] static rules per case → findings (proven / estimated)
   │
   ▼
[evaluate] objectives × cases × (findings + stored evidence) → verdicts / derived values
   │                                 ▲
   │                [evidence] SQLite store ◄── [monitor] lag series
   │                                        ◄── [drill]   drill results
   ▼
[report] text / markdown / json + exit code
```

Every stage is a pure function of its inputs except discovery, monitor and drill. That keeps the core testable with fixture topologies and no live cluster.

### Repository layout

The current implementation lives in `cmd/pg-resilience/`. The layout below also shows the planned lab, analysis packages, fixtures, and public API.

```
plumb/
  go.mod                        module github.com/mnantu/plumb
  Makefile                      build, check, lint, snapshot, release-check
  .github/workflows/            ci.yml and release.yml
  .goreleaser.yaml              release builds and archives
  .golangci.yaml                linter configuration
  cmd/
    pg-resilience/              main, cobra commands
    pg-restore-verify/          (next tool)
  pkg/                          empty until M6; only what the DBaaS imports
    resilience/                 Evaluate(...)
    topology/                   model the DBaaS adapter builds
    evidence/                   store interface
  internal/
    config/                     shared envelope (apiVersion/kind), parsing, validation, defaults, JSON Schema gen
    topology/                   model, provenance, config fingerprints
    discover/                   postgres, patroni, etcd, kubernetes collectors
    failover/                   Manager interface; patroni implementation
    evidence/                   store interface, sqlite implementation, invalidation
    report/                     shared report envelope, renderers, exit codes
    resilience/                 pg-resilience-specific code
      scenario/                 expansion
      analyze/                  rule catalog (one file per rule family)
      monitor/                  LSN timeline sampler, prometheus exporter
      drill/                    runner, loadgen, verifier, injectors/
      evaluate/                 verdict engine, derive mode
  lab/                          shared docker compose lab: 3 zones, patroni x3, etcd x3, pgbouncer x3, toxiproxy
  docs/
    adr/
    conventions.md              the shared conventions from §0
    resilience/rules/           one page per rule ID
  testdata/                     fixture topologies + golden reports
```

Code shared between tools (`config`, `topology`, `discover`, `failover`, `evidence`, `report`) sits directly under `internal/`. Tool-specific code sits under `internal/<tool>/`. A public package in `pkg/` can't expose types from `internal/`, so promoting the engine in M6 means moving `topology` and `evidence` to `pkg/` with it.

---

## 7. Topology model and discovery

```go
type Topology struct {
    Domains     map[DomainKind][]string       // zone → [eu-west-1a, ...]
    Nodes       []Node                        // name, zone, role, tags (nofailover, nosync), timeline, LSNs
    Replication ReplicationConfig             // synchronous_commit, synchronous_standby_names, quorum/priority
    Failover    FailoverConfig                // ttl, loop_wait, retry_timeout, maximum_lag_on_failover,
                                              // synchronous_mode, synchronous_mode_strict, failsafe_mode
    Consensus   []ConsensusMember             // etcd members + zones
    Routers     []Router                      // kind, zone, timing
    Fingerprint Fingerprints                  // per-category hashes
}
```

Each fact carries a **provenance**: `discovered(source, at)` or `declared(file:line)`.

**Sources:**
- **PostgreSQL:** `pg_settings`, `pg_stat_replication`, `pg_is_in_recovery()`, `pg_current_wal_flush_lsn()`, `pg_stat_database`, server version. Needs only the `pg_monitor` role.
- **Patroni:** `/cluster` (members, roles, tags, lag), `/config` (dynamic config).
- **etcd:** member list and health. Zones come from declared map or k8s labels.
- **Kubernetes (optional):** pod → node → `topology.kubernetes.io/zone`.

**Fingerprints:** hash the topology, failover config, replication config and router config **separately**, so evidence is invalidated only by the categories listed in `invalidated_by`.

**PostgreSQL support target.** Cover community-supported majors (15+ as of Dec 2026). Once the lab is in CI, test the oldest and newest supported majors.

---

## 8. Scenario expansion

- Selectors: `zone: any | <name>`, `node: primary | replica | any | <name>`, `component: <kind>` with `count`.
- `any` expands to one case per value. Combinations take the cross product, with duplicate cases removed.
- `primary_placement: any` (the default) evaluates every zone-loss case **as if the primary were in the lost zone**. The primary moves between nodes over time, so the current placement guarantees nothing.
- Cap the number of expanded cases (configurable, default 500). Fail with a clear message rather than silently truncating.
- Property tests: expansion is deterministic, complete and idempotent.

---

## 9. Static analysis rule catalog

Each rule has a stable ID, a docs page, a strength (`proven` or `estimated`), and outputs findings per case. Initial catalog:

**Redundancy (RED)**
- `RED-001`: at least one promotable standby survives the case (not `nofailover`, not lost).
- `RED-002`: consensus (etcd) quorum survives the case. Two zones can't do this, and the finding explains why.
- `RED-003`: at least one router instance survives in a domain that can reach the new primary.
- `RED-004`: storage domain matches node domain (informational; zone-bound volumes).

**Replication (REP)**
- `REP-001`: synchronous standby set after the loss. Under `synchronous_mode_strict` with no sync standby left, **writes stall** (RTO impact). In non-strict mode, Patroni degrades to async and **RPO 0 is no longer guaranteed**.
- `REP-002`: whether the `synchronous_commit` level supports the claimed RPO (`local`/`off` can't support RPO 0; `remote_write` is flagged with its caveat).
- `REP-003`: a sync-wait cancellation can leave a commit visible on the primary but not replicated. This is a caveat on any proven RPO 0.
- `REP-004`: whether `synchronous_standby_names` quorum (`ANY n`) or priority (`FIRST n`) can be satisfied by survivors.

**Failover (FO)**
- `FO-001`: interaction between `maximum_lag_on_failover` and RPO/RTO. A lagging standby is refused, which protects RPO but turns the case into a manual-recovery RTO.
- `FO-002`: `nofailover` tags shrink the candidate set.
- `FO-003`: RTO lower bound = detection (`ttl`) + `loop_wait` + promotion + router switchover (health-check interval × fall count, DNS TTL). If the bound exceeds the target, the result is **fail (estimated)**; otherwise it stays unknown until a drill.
- `FO-004`: `failsafe_mode` behaviour on consensus loss (informational).

**Routing (RT)**
- `RT-001`: DNS TTL or client connection caching longer than the RTO target.

A rule is a function `func(Topology, Case) []Finding`. Rules have no I/O, and each one is golden-tested against fixture topologies in `testdata/`.

---

## 10. Measuring replication lag (`monitor`)

**Default method: LSN timeline. It is read-only and needs no write access.**

1. On the primary, sample `(t, pg_current_wal_flush_lsn())` every `sample_interval`. Local flush is when `synchronous_commit=on` acknowledges, so this bounds acknowledged data.
2. In the same query, read each standby's `flush_lsn` and `replay_lsn` from `pg_stat_replication`.
3. Lag of standby *s* at time *t* = `t − t₀`, where *t₀* is the latest sample at which the primary's flush LSN was ≤ the standby's flush LSN. That is the age of the oldest acknowledged commit the standby doesn't have yet.
4. All timestamps come from **one host's clock**, so clock skew between hosts doesn't matter.

**Why not use `pg_stat_replication.*_lag`?** Those columns measure acknowledgement round-trips, not how old the data at risk is, and they go NULL when the server is idle.

**Optional method, `heartbeat_table`:** a 1s heartbeat row written on the primary and read on the standbys. It needs a write grant, but it also covers cascading replicas.

**Also recorded:**
- Replay backlog (`flush_lsn − replay_lsn`, in bytes) and replay rate. This estimates the extra time before promotion can complete (an RTO contribution).
- Primary commit rate from `xact_commit` deltas, which defines `peak` for drill load requirements.
- Settings where `synchronous_commit=off` is active. Acknowledgements happen before local flush there, so the tool flags them and can't bound RPO.

Samples go to the evidence store as downsampled series (raw for 48h, 1s max-buckets after that) and are exposed as Prometheus metrics.

---

## 11. Drill runner (`drill`)

### Flow
1. **Preflight:** check the environment is in `allowed_environments`; the cluster is healthy; replica lag is under the threshold; a recent backup exists; the operator typed `--confirm <cluster-name>`. `--dry-run` prints the full plan and exits.
2. **Load:** start `workers` writers through the **application's write path** (router, not direct to Postgres). Each worker inserts `(worker_id, seq, payload)` into `pgr_drill.writes` and appends `(seq, ack_monotonic_ts)` to a local fsynced log **only after the commit returns successfully**. Connections behave like the app: same timeouts, retry/backoff and reconnects.
3. **Steady state:** run long enough to establish a baseline, and confirm the load is ≥ `min_load`.
4. **Inject** the case's failure through the configured injector, and record the injection timestamp on the load generator's clock.
5. **Observe:** for each worker, time from injection to the next successful commit. Continue until every worker has recovered or `max_duration` passes.
6. **Heal:** undo the injection, wait for rejoin (pg_rewind or reinit), and confirm the cluster is healthy. Healing also runs on abort or SIGINT through deferred cleanup.
7. **Verify:** read every `(worker_id, seq)` back from the new primary.
   - acknowledged but missing → **lost**. The drill's RPO = injection time − ack time of the oldest lost write (0 if none).
   - present but not acknowledged → fine (outcome was unknown to the client).
   - duplicates or gaps after the first loss → reported as anomalies.
8. **Record:** drill evidence with RTO (max and p50 across workers), RPO, lost count, load level, all fingerprints and the injector used.

### Injectors (interface `Injector{ Plan, Inject, Heal }`)
- `docker` (lab): stop or kill containers, or disconnect networks for a whole simulated zone.
- `ssh`: `kill -9` the postmaster or Patroni, `iptables` partitions.
- `kubernetes`: delete or evict pods in a zone, and use NetworkPolicy to blackhole the zone.
- `aws_fis` (later): AZ power-interruption experiments.

---

## 12. Evidence store and invalidation

Tables (SQLite, schema migrated by the binary):
- `evidence(id, cluster, kind, case_id, observed_at, strength, fingerprints_json, payload_json)`
- `lag_samples(cluster, standby, ts, lag_ms, replay_backlog_bytes)` (downsampled)
- `commit_rate(cluster, ts, commits_per_s)`

**A piece of evidence is valid when:**
- it is younger than `max_age`, and
- for every category in `invalidated_by`, its fingerprint equals the current fingerprint, and
- for drills, its recorded load ≥ `min_load`.

Invalid evidence is still shown in reports as "stale: failover_config changed on 2026-11-02", so users can see *why* a previous pass no longer counts.

---

## 13. Evaluation semantics

### For each case where the primary is lost

**RPO**
1. If the config **proves** RPO 0 (a surviving sync standby, `synchronous_commit` ≥ `on`, strict mode or quorum still satisfiable): pass, with strength `proven` and the REP-003 caveat attached.
2. Otherwise use the lag series. At each sample *t*:
   - `candidates(t)` = surviving promotable standbys.
   - `rpo(t) = min over candidates of lag_s(t)`, because Patroni promotes the most advanced eligible member.
   - If every candidate's byte lag exceeds `maximum_lag_on_failover`, record *no automatic failover at t* (an RTO event).
3. Apply `statistic` (max/p99) over `window`. Result ≤ target → pass (`measured`). Otherwise fail, reporting the worst moment and the time spent over target.
4. A valid drill's measured RPO is also checked; whichever result is worse wins.

**RTO**
1. A static `FO-003` lower bound above the target → fail (`estimated`).
2. Any `RED-001/002/003` failure → fail (`proven`): no automatic recovery is possible.
3. A valid drill for this case → pass or fail (`drilled`), using the max across workers.
4. Otherwise → unknown, reporting the estimated bound.

### For cases where the primary survives
- RPO is 0 by definition, since no failover happens.
- RTO depends on whether writes stall (REP-001 under strict sync). If they do: fail (`proven`). If not: pass (`proven`).

### Derive mode
Report the tightest value that would pass under the same rules, with its strength, e.g. `rpo ≤ 18s (measured, max over 14d)`, `rto ≤ 71s (drilled 2026-11-20 @ 0.9x peak)`, or `rto unknown (estimated ≥ 34s)`.

---

## 14. CLI and output

In v0.1.0, `pg-resilience --help` lists the available commands, `--version` prints a one-line version, `version` prints the version, commit, and build date, and `completion` generates shell completion scripts. The following commands, report formats, and verdict exit codes are the planned interface for later milestones.

```
pg-resilience validate  policy.yaml                 # parse + schema + semantic checks
pg-resilience discover  policy.yaml                 # print topology with provenance + drift
pg-resilience check     policy.yaml                 # verdicts vs targets
pg-resilience assess    policy.yaml                 # derived commitments
pg-resilience monitor   policy.yaml [--listen :9187]
pg-resilience drill     policy.yaml --scenario zone-loss --case eu-west-1a --confirm orders-db [--dry-run]
pg-resilience evidence  list|show|prune policy.yaml
pg-resilience schema                                # print JSON Schema for the policy file
pg-resilience rules     [RULE-ID]                   # list / explain rules
```

Global flags: `--format text|markdown|json`, `--evidence-db path`, `--log-level`.

**Exit codes:** `0` all pass · `1` any fail · `2` unknown only (follows `report.unknown_is`) · `3` invalid policy · `4` runtime error (discovery or connection).

**Text report example:**
```
orders-db · check · 2026-12-05T10:12Z · policy v1alpha1

zone-loss[eu-west-1a]  RPO ≤5s   FAIL     measured  max lag 18s at 2026-11-28 19:02 (14d window; 41m over target)
zone-loss[eu-west-1a]  RTO ≤2m   PASS     drilled   71s to first write @ 0.9x peak (2026-11-20)
zone-loss[eu-west-1b]  RTO ≤2m   UNKNOWN  estimated ≥34s; no valid drill (stale: failover_config changed 2026-11-02)
primary-crash          RPO 0s    FAIL     proven    synchronous_commit=local; no synchronous standby   [REP-002]

1 pass · 2 fail · 1 unknown
```

The JSON report has its own versioned schema (`reportVersion`), so CI and the DBaaS can depend on it.

---

## 15. Security and safety

- **Least privilege:** the monitor role has `pg_monitor` only. The drill role owns only the `pgr_drill` schema. No superuser anywhere.
- **Credentials:** never inline. Use pgpass files, `${ENV}` references, or files mounted from a secret store. Redact DSNs in logs and reports.
- **TLS:** verified by default for Postgres, Patroni and etcd. Insecure modes require explicit flags.
- **Drill guardrails:** environment allow-list, typed `--confirm`, preflight checks, abort conditions, guaranteed heal and `--dry-run`. Production drills need the policy to explicitly allow `production` **and** a separate `--allow-production` flag.
- **No writes outside `pgr_drill`**, and none at all except during drills (or the opt-in heartbeat).
- **Audit log:** every drill writes an append-only JSON log of each step with timestamps.

---

## 16. Testing strategy

| Level | What | How |
|---|---|---|
| Unit | config validation, expansion, every rule, evaluation math | table tests and golden files against `testdata/` fixtures |
| Property | scenario expansion, lag computation (monotonic LSN series) | `testing/quick` or `pgregory.net/rapid` |
| Fuzz | policy parser | Go native fuzzing |
| Integration | discovery against real Patroni/etcd/Postgres | `testcontainers-go`, lab compose |
| End-to-end | real drills in the lab: zone loss, primary kill, partition | lab with Toxiproxy-injected lag to create **known** RPO violations |
| Accuracy | the instrument itself | inject a known lag (e.g. 3s via Toxiproxy) and assert the measured lag is 3s ± sample_interval; inject a known outage length and assert RTO accuracy |

The accuracy tests matter most: they are what makes the numbers trustworthy.

**Current CI.** Pull requests and pushes to `main` run formatting, vet, Go tests, a build, and lint on Go 1.26 and 1.27. A separate job validates the GoReleaser configuration. Add property and fuzz tests as the rules and parser land, then add a nightly PostgreSQL matrix when the lab is available. [CI workflow](.github/workflows/ci.yml)

---

## 17. Project hygiene

- Use conventional commits. GoReleaser generates the changelog for each tagged GitHub Release. [Release workflow](.github/workflows/release.yml)
- `docs/`: concepts (the vocabulary from §4), policy reference (generated from the schema), one page per rule, a drill safety guide and an "interpreting reports" guide.
- ADRs in `docs/adr/`. The first ones: ADR-0001 plumb as a separate toolbox repo that the DBaaS depends on; ADR-0002 Go; ADR-0003 LSN timeline over heartbeat table; ADR-0004 SQLite evidence store.
- Semantic versioning for the `plumb` module. Because it's one module, all binaries share a version and release from one tag. The policy `apiVersion` and the report `reportVersion` are versioned independently of the binaries.

---

## 18. Milestones

**M0 progress (2026-12-06) — complete.** The Go module, CLI, and [shared conventions](docs/conventions.md) are in place. CI passed for the v0.1.0 commit and the tag workflow published archives for Linux, macOS, and Windows with checksums. The three-zone Compose lab is shipped ([`lab/`](lab/README.md)): `make lab-up` brings up a healthy cluster, the application route was verified end to end, and a full failover drill (leader loss → re-election → PgBouncer re-point → writes resume) was exercised. **M0 is done; work continues with M1.** [v0.1.0 release](https://github.com/mnantu/plumb/releases/tag/v0.1.0)

| # | Milestone | Deliverable | Done when |
|---|---|---|---|
| M0 | plumb foundations | `plumb` repo and Go module, CI, lint, GoReleaser set up for multiple binaries, shared conventions documented (config envelope, report envelope, exit codes, credentials), **lab** (3 zones, Patroni x3, etcd x3, PgBouncer x3, Toxiproxy) | `make lab-up` brings up a healthy cluster, CI passes, and a `v*` tag publishes a `pg-resilience` binary with help and version information |
| M1 | Policy + static analysis | `validate`, `schema`, `check` using **declared** topology only; scenario expansion; RED/REP/FO/RT rules; text and JSON reports; exit codes | fixture topologies (2-zone, 3-zone, async-only, strict-sync, etcd-skewed) produce correct golden reports |
| M2 | Discovery | Postgres/Patroni/etcd collectors, k8s labels, provenance, drift warnings, fingerprints; `discover` | `check` against the lab matches the declared-fixture result; changing Patroni config changes the fingerprint |
| M3 | Lag evidence | `monitor`, LSN timeline, evidence store, RPO evaluation, `assess` mode, Prometheus metrics | Toxiproxy-injected lag is measured within ± sample_interval; RPO verdicts flip correctly |
| M4 | Drills (lab) | drill runner, load generator, verifier, `docker` injector, preflight/abort/heal, RTO evaluation, evidence invalidation | lab zone-loss drill reports correct RTO/RPO; a forced async loss is detected as lost acknowledged writes |
| M5 | Real environments | `ssh` and `kubernetes` injectors, production guardrails, audit log, `evidence prune` | drill runs against a staging cluster on k8s end to end |
| M6 | DBaaS integration | public API in `pkg/` (`resilience`, `topology`, `evidence`), policy generated from service tier, provisioning gate, scheduled monitor, drift alerting | the DBaaS refuses to mark a cluster "ready" when its tier's objectives fail statically |

M1 is useful on its own: static checks alone catch the most common real mistakes (etcd quorum placement, two-zone setups, sync settings that can't support RPO 0, failover timing above the target).

**After M1, pause pg-resilience and build `pg-restore-verify` (see §0), then continue with M2.** Building the second tool at this point is also when shared code gets extracted for real.

---

## 19. DBaaS integration (M6, design now)

**Boundary between the repos:**
- At M6 the DBaaS repo will import `github.com/mnantu/plumb/pkg/...` and pin a plumb version in its `go.mod`. plumb never imports DBaaS code.
- The DBaaS keeps its own cluster spec. A small adapter **in the DBaaS repo** converts that spec into a plumb `ResiliencePolicy` and `Topology`. No DBaaS types appear in plumb.
- For development across both repos, use a local, uncommitted `go.work` that points the DBaaS at your plumb checkout.
- Until M6, nothing lives in `pkg/`. Moving a package there is the moment its API becomes a promise.

**Integration points:**
- **Tier → policy:** each DBaaS service tier (e.g. `single-az`, `multi-az`, `multi-az-sync`) maps to a policy template. Provisioning renders it per cluster.
- **Gates:**
  - *Provision gate*: static `check` must pass before a cluster is marked ready.
  - *Change gate*: proposed config changes (failover timing, sync settings, topology) are evaluated against the policy **before** being applied. The engine runs on a hypothetical topology, which is just another input.
  - *Continuous*: the monitor runs per cluster; verdict changes raise alerts.
- **SLA basis:** periodic `assess` output per tier becomes the evidence base for what can be put in a customer SLA.
- **Storage:** swap SQLite for a Postgres evidence backend behind the same `evidence.Store` interface.

Shape the engine for this from M1, even while it's internal: `resilience.Evaluate(ctx, Policy, Topology, evidence.Store) (Report, error)`, a pure function plus a read-only store. M6 then only moves packages; the logic doesn't change.

---

## 20. Risks and open questions

| Risk / question | Mitigation / decision needed |
|---|---|
| Failover managers differ a lot (Patroni vs CloudNativePG semantics) | `failover.Manager` interface from M1; implement Patroni only until v1 ships |
| Lag sampling misses sub-interval spikes | default 250ms; document resolution; heartbeat method as cross-check |
| Drills on shared staging disrupt other teams | environment allow-list, schedules, `--dry-run`, clear audit log |
| `primary_placement: any` may be too pessimistic for teams that pin the primary | allow `current`, but label results as "valid while primary stays in <zone>" |
| Cascading replicas and delayed standbys | exclude delayed standbys (`recovery_min_apply_delay`) from candidates; cascading handled by heartbeat method (v1.x) |
| What counts as "peak" load | default: p99 of 1-minute commit rate over window; configurable |
| Region loss / backup RPO | v2: add `region` domain, WAL archive location and archive lag as evidence |
| DBaaS reference architecture | The DBaaS design uses Go. Patroni is the first Plumb integration. Revisit CloudNativePG after the DBaaS evaluation. [Plan review](docs/plan-review.md) |
| Repository and module name | The repository is `mnantu/plumb` on GitHub. Its Go module is `github.com/mnantu/plumb`. |
| **Open:** Will plumb be open source while the DBaaS stays closed? | Decides the license (Apache-2.0 suggested) and whether docs are public |
