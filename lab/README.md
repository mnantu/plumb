# plumb lab

A three-zone PostgreSQL HA lab for exercising the plumb tools (PLAN.md §18, M0):
Patroni x3 on PostgreSQL 16, etcd x3 as the DCS, PgBouncer x3 (one per zone)
with leader-aware routing, and Toxiproxy for failure injection.

## Topology

```
                        ┌─────────────── app network ───────────────┐
                        │                                           │
   host:15432 ──► pgb1 ──┼──► pgb2 (zone-2) ──► pgb3 (zone-3) ──► toxiproxy :8474
                        │        (all follow the leader key)
                        └───────────────────────────────────────────┘
   backbone network:  etcd1 ─ etcd2 ─ etcd3   (Raft quorum, DCS)
                      patroni1 ─ patroni2 ─ patroni3  (1 primary + 2 streaming replicas)
   zone networks:     zone-1 = etcd1/patroni1/pgb1   zone-2 = etcd2/patroni2/pgb2
                      zone-3 = etcd3/patroni3/pgb3   (later milestones drop a whole zone)
```

## Components

| Service | Image | Notes |
|---|---|---|
| `etcd1..3` | `plumb-lab/etcd` (built `FROM scratch`, etcd 3.5.15) | static binaries staged into `lab/etcd/bin/`; healthcheck via `etcdctl endpoint health` |
| `patroni1..3` | `plumb-lab/patroni` (built on `postgres:16`) | Patroni 4.1.5 + psycopg3; scope `plumb-lab`; healthcheck = `/patroni/health` (200 only while the node is RUNNING) |
| `pgb1..3` | `plumb-lab/pgbouncer` (built on `edoburu/pgbouncer`) | entrypoint follows the etcd leader key; on change it re-renders `[databases]` and SIGHUPs pgbouncer — existing client sessions are not dropped |
| `toxiproxy` | `shopify/toxiproxy:2.1.4` | API on host port 8474; no proxies defined — drills add them via the API |

## Run

```sh
make lab-up     # stage etcd binaries, build, up, wait for health, run the app-route write test
make lab-down   # stop everything and remove the etcd volumes
make lab-stop   # stop, keep volumes
```

`make lab-up` ends by writing a row through the application route
(`pgb1` → current leader) and printing `patronictl list` plus the etcd cluster
status as evidence.

## Application route

- Host port **15432** → `pgb1:5432` (PgBouncer) → current Patroni leader.
- User `postgres`, password `plumb` (lab-only credentials, see the note below).
- Example:

  ```sh
  docker run --rm --network plumb-lab_app -e PGPASSWORD=plumb postgres:16 \
    psql -h pgb1 -U postgres -d postgres -c 'select pg_is_in_recovery()'
  ```

- Patroni REST API (from inside the backbone network): `http://patroniN:8008`.
- Cluster state (Patroni 4.x has no `patroni list`; `patronictl` takes the
  config with a group-level `-c` before the subcommand):
  `docker compose -f lab/docker-compose.yml exec -T patroni1 patronictl -c /etc/patroni/patroni.yml list plumb-lab`
- Toxiproxy API: `http://localhost:8474` (e.g. `curl localhost:8474/proxies`).

## Authentication model (lab)

- PostgreSQL: Patroni generates `pg_hba.conf` with **`trust`** on every host
  and local line (see [`lab/patroni/patroni.yml.template`](patroni/patroni.yml.template)).
  The `postgres` and `replica` users are created with passwords from
  `postgresql.authentication`, but no `pg_hba` line actually verifies them.
- Why not `scram-sha-256`: the PgBouncer build this lab ships (1.26.1 via
  `edoburu/pgbouncer`) cannot complete a SCRAM-SHA-256 handshake with an
  upstream server — it fails even with a SCRAM verifier in `userlist.txt` —
  which would break the application route. `trust` removes that variable;
  the lab's purpose is failover and replication behaviour, not authentication.
- PgBouncer: client auth is `plain` — the client still presents the
  password and pgbouncer compares it against `userlist.txt`; the
  pgbouncer→backend leg is then accepted by PostgreSQL via `trust`.

## Failover drill (manual)

```sh
# find the leader, then stop that node
docker compose -f lab/docker-compose.yml exec -T patroni1 patronictl -c /etc/patroni/patroni.yml list plumb-lab
docker stop plumb-lab-patroni<leader>-1

# etcd re-elects; pgbouncer logs "leader changed ...; reloading"
docker logs plumb-lab-pgb1-1 --tail 5

# write again through the same application route
make lab-test
```

## Credentials

Everything here is lab-only: `postgres`/`plumb`, no TLS, no secrets
management. Do not copy this configuration into anything that is not a
local throwaway lab.
