# Plumb plan review

**Start with declared-topology checks in a local Patroni lab.** The companion DBaaS plan names Go and three PostgreSQL/Patroni VMs, each with an etcd voter in a separate zone. Its cloud load balancer checks Patroni's `/primary` endpoint. Use this as the reference fixture while the DBaaS team evaluates CloudNativePG. A local HAProxy route can exercise that contract. Label its timings as lab observations.

## Changes before implementing the rules

| Priority | Draft sections | Decision |
| --- | --- | --- |
| M1 | §5, §7, §18 | Define how an offline policy supplies PostgreSQL members, promotability, etcd voters and their zones, replication settings, and the application write route. The example currently delegates most of those facts to discovery, which arrives in M2. A missing fact should produce an `unknown` with the missing input named. |
| M1 | §9 FO-003, §13 | Treat the sum of TTL, polling, promotion and routing as a timing estimate. A failure can occur partway through a lease or health-check interval, and checks can overlap. Emit a static RTO failure only when the modeled case rules out recovery by the deadline. Evaluate the application route even when the primary survives. |
| M1–M3 | §10, §13 | Separate a WAL flush observation from a client commit acknowledgement. Sampled LSNs have finite resolution, applications can override `synchronous_commit` per transaction, and the fastest survivor may be ineligible for promotion. Keep claims conditional on the actual acknowledgement policy, eligible candidates, timeline and sample coverage. Report missing coverage as unknown. |
| Before M4 | §0, §11, §14 | Resolve the promise of a read-only deployment that contains no injector code. Ship the drill runner as a separate executable if that promise stands. Record both first recovered writer and last recovered writer, then specify which statistic the RTO objective evaluates. |

Patroni documents its election conditions and timeout settings, including the effect of `primary_start_timeout` on primary crashes. PostgreSQL documents the transaction-level durability overrides. [Patroni dynamic configuration](https://patroni.readthedocs.io/en/latest/dynamic_configuration.html), [Patroni replication modes](https://patroni.readthedocs.io/en/latest/replication_modes.html), [PostgreSQL replication settings](https://www.postgresql.org/docs/current/runtime-config-replication.html).

## First acceptance case

Use the repository's module path, `github.com/mnantu/plumb`. Give `pg-resilience check` a declared three-zone fixture, remove the zone containing the primary, and report which two of three voting members survive. Quorum alone leaves the client RTO unknown. Then move two voters into the failed zone and assert that the report explains why automatic promotion cannot obtain quorum under the declared configuration. Both runs should work offline and identify the facts used.
