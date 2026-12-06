# plumb lab — Patroni 4.x on the official PostgreSQL 16 image.
#
# Patroni 4.x is driven by psycopg (v3); the `etcd3` extra pulls in the
# python-etcd client. Everything runs as the image's `postgres` user.
FROM postgres:16

# Note on proxy handling: in some sandboxes egress is split — apt sources
# are reachable directly while PyPI only works through a MITM HTTPS proxy
# (or vice versa). So the apt step below explicitly unsets the proxy env,
# and the pip step keeps them (supplied as HTTP(S)_PROXY/NO_PROXY build
# args by the root Makefile; empty in plain environments).
#
# ca-certificates: provides the system trust store + update-ca-certificates,
# used by python/openssl for TLS verification.
RUN env -u HTTP_PROXY -u HTTPS_PROXY -u NO_PROXY -u http_proxy -u https_proxy -u no_proxy \
    apt-get update \
 && apt-get install -y --no-install-recommends python3 python3-pip ca-certificates \
 && rm -rf /var/lib/apt/lists/*

# lab/patroni/ca.pem is empty by default. When the build environment routes
# egress through a MITM HTTPS proxy (e.g. the sbx sandbox), `make lab-stage`
# writes the proxy CA there so pip can verify PyPI. Outside such environments
# the file is empty and this is a no-op.
COPY patroni/ca.pem /usr/local/share/ca-certificates/plumb-lab-proxy-ca.crt
RUN if [ -s /usr/local/share/ca-certificates/plumb-lab-proxy-ca.crt ]; then \
      update-ca-certificates; \
    fi

RUN pip3 install --no-cache-dir --break-system-packages \
      'patroni[etcd3]~=4.1.5' \
      'psycopg[binary]>=3.0'

# Shared template; the entrypoint renders the per-node `name`.
COPY patroni/patroni.yml.template /etc/patroni/patroni.yml.template
COPY patroni/entrypoint.sh /usr/local/bin/patroni-entrypoint.sh

RUN chmod +x /usr/local/bin/patroni-entrypoint.sh \
 && chown postgres:postgres /etc/patroni

# Patroni must not run as root (initdb refuses); the official postgres
# image provides the unprivileged `postgres` user.
USER postgres

ENTRYPOINT ["/usr/local/bin/patroni-entrypoint.sh"]
