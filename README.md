<div align="center">

# tcplens

**eBPF-powered TCP latency and retransmit metrics for every Kubernetes pod — no sidecars, no tcpdump.**

[![CI](https://github.com/mehdi124/tcplens/actions/workflows/ci.yml/badge.svg)](https://github.com/mehdi124/tcplens/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/mehdi124/tcplens)](https://goreportcard.com/report/github.com/mehdi124/tcplens)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
![Status](https://img.shields.io/badge/status-early%20development-orange)

</div>

> [!NOTE]
> tcplens is in early development. All the metrics below work today, labeled by pod and workload
> on Kubernetes or by IP address on a single Linux host; the Helm chart and Grafana dashboard are
> next. Star or watch the repo to follow progress.

## Why tcplens?

When a service gets slow, the first question is always the same: **is it the network or the
application?** Answering it usually means `kubectl exec`, `tcpdump` and an hour of reading
packet captures.

tcplens answers it from the kernel, continuously, for every pod:

- **Zero instrumentation.** No sidecars, no code changes, no service mesh. One DaemonSet.
- **Per pod and per workload.** See retransmits, RTT and connect latency between `checkout` and
  `payments`, not between two IP addresses.
- **Built to stay on in production.** Events are aggregated inside the kernel with eBPF, so the
  agent does no per-packet work in user space and never reads payloads.

## What you get

| Metric | Answers |
| --- | --- |
| [`tcplens_tcp_retransmits_total`](docs/features/retransmits.md) | Which pods are losing packets, and to which peers? |
| [`tcplens_tcp_rtt_seconds`](docs/features/rtt.md) | What is the real network round-trip time between two workloads? |
| [`tcplens_tcp_connect_duration_seconds`](docs/features/connect-latency.md) | Is connection setup slow, refused or timing out? |
| [`tcplens_tcp_resets_total`](docs/features/resets.md) | Who is resetting connections? |
| [`tcplens_tcp_connections_opened_total` / `_closed_total`](docs/features/connections.md) | Is a client opening a new connection for every request? |

Every series names both ends by pod and workload, so queries read like your architecture:

```
tcplens_tcp_retransmits_total{local_namespace="shop",local_pod="checkout-7d9f8b6c5-x2x4z",local_workload="checkout",remote_namespace="shop",remote_workload="payments",remote_kind="service",port="8080",role="client",state="ESTABLISHED"} 42
```

Peers are labeled by workload, Service, node or external address, and each pod gets at most 50
peers before the rest are counted as `other`, so a port scan cannot blow up your Prometheus. See
[Kubernetes labels](docs/features/kubernetes-labels.md) and
[cardinality limits](docs/features/cardinality.md).

## Quick start

Run it on any Linux host with BTF (standalone mode):

```bash
git clone https://github.com/mehdi124/tcplens.git && cd tcplens
make build
sudo ./bin/tcplens-agent
curl -s localhost:9890/metrics | grep ^tcplens_
```

See [Getting started](docs/getting-started.md) for configuration and a packet-loss demo.

On Kubernetes, coming with v0.1:

```bash
helm repo add tcplens https://mehdi124.github.io/tcplens
helm install tcplens tcplens/tcplens -n tcplens --create-namespace
```

## How it works

```
 kernel      tracepoints / fentry  ──►  per-CPU BPF maps  (counters, log2 histograms)
                                               │
 tcplens     read maps ─► add pod & workload labels ─► Prometheus /metrics
```

Small C programs attach to stable kernel tracepoints (with fentry fallbacks), aggregate
TCP events in BPF maps, and the Go agent turns them into Prometheus metrics labelled with
Kubernetes metadata.

## Requirements

- Linux kernel 5.8+ with BTF (`/sys/kernel/btf/vmlinux`) — EKS, GKE, AKS, Ubuntu 22.04+,
  Debian 12+ and RHEL 9 all qualify
- cgroup v2 for per-pod attribution
- Kubernetes 1.27+ (or run standalone on any Linux host)

## Roadmap

- [x] TCP retransmit counters on a single host
- [x] RTT, connect latency, resets and connection churn (IPv4 and IPv6)
- [x] Pod and workload labels with bounded cardinality
- [ ] Helm chart and Grafana dashboard
- [ ] End-to-end tests with injected packet loss and delay
- [ ] v0.1.0 release
- [ ] Later: DNS latency, drop reasons, OTLP export, `kubectl tcplens top`

## Documentation

See [`docs/`](docs/). Every feature has its own page under [`docs/features/`](docs/features/).

## Contributing

Contributions are welcome! Read [CONTRIBUTING.md](CONTRIBUTING.md) to get started, and please
report security issues as described in [SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE)
