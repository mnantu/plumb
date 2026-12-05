FROM golang:1.27.4-bookworm AS toolchain
FROM scratch
COPY --from=toolchain /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}"
