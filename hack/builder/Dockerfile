# Builder image with the eBPF toolchain. Used by `make docker-generate` and `make docker-test-bpf`
# so eBPF code can be built and tested from macOS (Docker Desktop runs a Linux kernel with BTF).
FROM golang:1.26 AS go

FROM ubuntu:24.04
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      clang llvm libbpf-dev linux-tools-generic iproute2 iptables iperf3 make git ca-certificates curl \
 && ln -sf "$(ls -d /usr/lib/linux-tools/*/bpftool | head -n1)" /usr/local/bin/bpftool \
 && rm -rf /var/lib/apt/lists/*
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:/root/go/bin:$PATH \
    GOFLAGS=-buildvcs=false \
    GOTOOLCHAIN=auto
WORKDIR /src
