# plumb lab — etcd 3.5.15 on scratch.
#
# The image is `FROM scratch`, so nothing can be installed at build time:
# the static etcd/etcdctl binaries are staged into lab/etcd/bin/ before the
# build (see `make lab-up` / `make lab-stage`). Build them with
# CGO_ENABLED=0 if they are missing — the files in lab/etcd/bin/ are
# deliberately not committed (see .gitignore).
FROM scratch

COPY etcd/bin/etcd     /usr/local/bin/etcd
COPY etcd/bin/etcdctl  /usr/local/bin/etcdctl

EXPOSE 2379 2380

# Per-node cluster arguments are supplied by docker-compose (`command:`).
ENTRYPOINT ["/usr/local/bin/etcd"]
