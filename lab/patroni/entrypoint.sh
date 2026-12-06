#!/bin/sh
# Render the shared Patroni config for this node and run it in the foreground.
set -eu

: "${PATRONI_NAME:?PATRONI_NAME must be set (docker-compose sets it per node)}"

sed "s/__NODE_NAME__/${PATRONI_NAME}/g" /etc/patroni/patroni.yml.template > /etc/patroni/patroni.yml

# Docker initializes named volumes with 0777 (+sticky); PostgreSQL requires
# the data directory to be 0700 or 0750, so tighten it if it already exists
# (initdb of a fresh one sets 0700 on its own).
[ -d /var/lib/postgresql/data ] && chmod 0700 /var/lib/postgresql/data

exec patroni /etc/patroni/patroni.yml
