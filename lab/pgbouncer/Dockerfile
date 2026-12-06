# plumb lab — PgBouncer with leader-aware routing.
#
# Base image: edoburu/pgbouncer (runs as postgres, pgbouncer on PATH).
# We add the etcdctl client plus a custom entrypoint that follows the
# Patroni leader key in etcd and re-points [databases] on failover.
FROM edoburu/pgbouncer:latest

COPY etcd/bin/etcdctl /usr/local/bin/etcdctl
COPY pgbouncer/entrypoint.sh /usr/local/bin/pgb-entrypoint.sh

USER root
RUN chmod +x /usr/local/bin/pgb-entrypoint.sh
USER postgres

ENTRYPOINT ["/usr/local/bin/pgb-entrypoint.sh"]
