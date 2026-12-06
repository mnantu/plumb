#!/bin/sh
# plumb lab — leader-aware PgBouncer entrypoint.
#
# Waits for a Patroni leader in etcd, renders pgbouncer.ini pointing at the
# current leader, starts pgbouncer daemonized, then keeps watching the
# leader key. On leader change the ini is re-rendered and pgbouncer is sent
# a SIGHUP, which reloads [databases] without dropping client sessions that
# are already established.
set -eu

SCOPE="${PATRONI_SCOPE:-plumb-lab}"
PG_USER="${PG_USER:-postgres}"
PG_PASSWORD="${PG_PASSWORD:?PG_PASSWORD must be set}"
ETCD_ENDPOINTS="${ETCD_ENDPOINTS:-http://etcd1:2379,http://etcd2:2379,http://etcd3:2379}"

INI=/etc/pgbouncer/pgbouncer.ini
USERLIST=/etc/pgbouncer/userlist.txt
PIDFILE=/tmp/pgbouncer.pid

render_ini() {
  leader="$1"
  cat > "$INI" <<EOF
[databases]
postgres = host=${leader} port=5432 user=${PG_USER} password=${PG_PASSWORD}

[pgbouncer]
pidfile = ${PIDFILE}
listen_addr = 0.0.0.0
listen_port = 5432
auth_type = plain
auth_user = ${PG_USER}
admin_users = ${PG_USER}
pool_mode = transaction
max_client_conn = 200
default_pool_size = 20
server_connect_timeout = 5
client_login_timeout = 5
EOF
  cat > "$USERLIST" <<EOF
"${PG_USER}" "${PG_PASSWORD}"
EOF
  chmod 640 "$INI" "$USERLIST"
}

leader() {
  # Patroni 4.x stores the leader under /service/<scope>/leader (older
  # versions used /patroni/<scope>/); the value is the member name as
  # plain text (e.g. "patroni1"), not JSON.
  etcdctl get "/service/${SCOPE}/leader" \
    --endpoints="$ETCD_ENDPOINTS" --print-value-only 2>/dev/null \
    | head -n 1 | tr -d '[:space:]'
}

LEADER=""
while [ -z "$LEADER" ]; do
  LEADER="$(leader || true)"
  if [ -z "$LEADER" ]; then
    echo "pgbouncer: waiting for a Patroni leader in etcd..."
    sleep 2
  fi
done

echo "pgbouncer: initial leader is ${LEADER}"
render_ini "$LEADER"
/usr/bin/pgbouncer -d "$INI"

while :; do
  sleep 5
  NEW="$(leader || true)"
  if [ -n "$NEW" ] && [ "$NEW" != "$LEADER" ]; then
    echo "pgbouncer: leader changed ${LEADER} -> ${NEW}; reloading"
    LEADER="$NEW"
    render_ini "$LEADER"
    kill -HUP "$(cat "$PIDFILE")"
  fi
done
