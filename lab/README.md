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
(`pgb1` → current leader) and printing `patroni list` plus the etcd cluster
status as evidence.

## Application route

- Host port **15432** → `pgb1:5432` (PgBouncer) → current Patroni leader.
- User `postgres`, password `plumb` (lab-only credentials, see the note below).
- Example:

  ```sh
  docker run --rm --network plumb-lab_app -e PGPASSWORD=plumb postgres:16 \
    psql -h pgb1 -U postgres -d postgres -c 'select pg_is_in_recovery()'
  ```

- Patroni REST API (from inside the backbone network): `http://patroniN:8008`,
  e.g. `docker compose -f lab/docker-compose.yml exec -T patroni1 patroni list`.
- Toxiproxy API: `http://localhost:8474` (e.g. `curl localhost:8474/proxies`).

## Authentication model (lab)

- PostgreSQL: Patroni generates `pg_hba.conf` as `host all all all scram-sha-256`
  (+ a replication line); the `postgres` and `replica` users get their
  passwords from `postgresql.authentication` in the Patroni config.
- PgBouncer: client auth is `plain` — the client presents the plaintext
  password and pgbouncer compares it against `userlist.txt`. The
  pgbouncer→backend leg then negotiates SCRAM normally with PostgreSQL.
  This keeps the scratch/shell-based images free of SCRAM-verifier
  tooling while still exercising a password-authenticated path.

## Failover drill (manual)

```sh
# find the leader, then stop that node
docker compose -f lab/docker-compose.yml exec -T patroni1 patroni list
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
