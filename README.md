<div align="center">

<img src="docs/assets/logo.svg" alt="" width="96" height="96">

# tcplens

**eBPF-powered TCP latency and retransmit metrics for every Kubernetes pod — no sidecars, no tcpdump.**

[![CI](https://github.com/mehdi124/tcplens/actions/workflows/ci.yml/badge.svg)](https://github.com/mehdi124/tcplens/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/mehdi124/tcplens)](https://goreportcard.com/report/github.com/mehdi124/tcplens)
[![Release](https://img.shields.io/github/v/release/mehdi124/tcplens?sort=semver)](https://github.com/mehdi124/tcplens/releases)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

</div>

![tcplens Grafana dashboard showing retransmits caused by packet loss on one pod](docs/assets/grafana-dashboard.jpg)

> [!NOTE]
> tcplens is at v0.x: the metrics, chart and dashboard work and are tested end to end on kind,
> and metric names may still change before v1.0 (always called out in the release notes).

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
| [`tcplens_tcp_drops_total`](docs/features/drops.md) | Which packets does the kernel drop, and why: firewall, full backlog, closed port? |
| [`tcplens_dns_request_duration_seconds`](docs/features/dns.md) (opt-in) | Which pods wait on slow or failing DNS, and which server answers? |

Every series names both ends by pod and workload, so queries read like your architecture
([all metrics and labels](docs/metrics.md)):

```
tcplens_tcp_retransmits_total{local_namespace="shop",local_pod="checkout-7d9f8b6c5-x2x4z",local_workload="checkout",remote_namespace="shop",remote_workload="payments",remote_kind="service",port="8080",role="client",state="ESTABLISHED"} 42
```

Peers are labeled by workload, Service, node or external address, and each pod gets at most 50
peers before the rest are counted as `other`, so a port scan cannot blow up your Prometheus. See
[Kubernetes labels](docs/features/kubernetes-labels.md) and
[cardinality limits](docs/features/cardinality.md).

## Questions it answers

**Which workloads are losing packets, and to whom?**

```promql
sum by (local_workload, remote_workload, port) (rate(tcplens_tcp_retransmits_total[5m])) > 0
```

**Is the network slow, or the service?** The round-trip time is what the network adds; if it is
flat while request latency climbs, look at the application.

```promql
sum by (local_workload, remote_workload) (rate(tcplens_tcp_rtt_seconds_sum[5m]))
  /
sum by (local_workload, remote_workload) (rate(tcplens_tcp_rtt_seconds_count[5m]))
```

**Which connections are refused or time out?**

```promql
sum by (local_workload, remote_workload, port, result) (
  rate(tcplens_tcp_connect_duration_seconds_count{result!="ok"}[5m])) > 0
```

**How long does connection setup take to the database, p99?**

```promql
histogram_quantile(0.99, sum by (le) (
  rate(tcplens_tcp_connect_duration_seconds_bucket{remote_workload="postgres", result="ok"}[5m])))
```

Each [feature page](docs/features/) has more queries, and [Grafana](docs/grafana.md) has
ready-made alert rules.

## Quick start

On Kubernetes, with the Prometheus Operator and Grafana from kube-prometheus-stack:

```bash
helm repo add tcplens https://mehdi124.github.io/tcplens
helm install tcplens tcplens/tcplens -n tcplens --create-namespace \
  --set serviceMonitor.enabled=true \
  --set serviceMonitor.labels.release=kube-prometheus-stack \
  --set grafanaDashboard.enabled=true
```

Without Helm: `kubectl apply -f` [`deploy/manifests/tcplens.yaml`](deploy/manifests/tcplens.yaml).
Using OpenTelemetry instead of Prometheus? Add `--set otlp.endpoint=http://<collector>:4318` to
push the same metrics over [OTLP](docs/features/otlp.md).

See [Installation](docs/installation.md) for other Prometheus setups, Pod Security admission and
upgrades.

No Prometheus yet? The [`kubectl tcplens top`](docs/features/top.md) plugin reads the agents
directly and shows the busiest and unhealthiest workload pairs in the terminal:

```bash
kubectl tcplens top -n shop --sort retransmits --watch
```

On any Linux host with BTF (standalone mode, labeled by IP address):

```bash
git clone https://github.com/mehdi124/tcplens.git && cd tcplens
make build
sudo ./bin/tcplens-agent
curl -s localhost:9890/metrics | grep ^tcplens_
```

See [Getting started](docs/getting-started.md) for a packet-loss demo.

## Grafana dashboard

One dashboard shows retransmits, RTT, connect latency and failures, resets and connection churn
per workload pair, and points at the pods behind a problem. See [Grafana dashboard](docs/grafana.md).

## How it works

```mermaid
flowchart LR
    hooks["TCP tracepoints<br/>(fentry fallback)"] --> maps[("per-CPU BPF maps<br/>counters, log2 histograms")]
    maps -- "read every 5 s" --> agent["tcplens-agent<br/>cgroup → pod, IP → workload<br/>peer limit"]
    k8s[("Kubernetes API")] -- "watch" --> agent
    agent -- "/metrics" --> prom["Prometheus"] --> grafana["Grafana"]
```

Small C programs attach to stable kernel tracepoints (with fentry fallbacks) and count TCP
events in per-CPU maps, keyed by peer and service port rather than by connection, so the cost
stays flat however many connections a node opens. The Go agent reads the maps every few
seconds, names each end by pod and workload, and serves Prometheus metrics. Measured at 10,000
new connections per second: 0.1% of a core in user space and 25 MiB of memory
([performance](docs/performance.md)). See [architecture](docs/architecture.md) for the details.

## How it compares

tcplens is deliberately narrow: TCP health metrics per workload, in Prometheus, on any CNI.

| | Scope | Needs | Reach for it when |
| --- | --- | --- | --- |
| **tcplens** | TCP retransmits, RTT, connect latency, resets, drop reasons, churn as Prometheus metrics per workload pair | One DaemonSet, any CNI, kernel 5.8+ with BTF | You want always-on network health signals next to your existing Prometheus metrics and alerts |
| `tcpdump` / Wireshark | Every packet, on one interface | Shell access to the node or pod | You need to see the packets of one specific problem |
| [Cilium Hubble](https://github.com/cilium/hubble) | Flow logs and L3–L7 visibility, network policy verdicts | Cilium as the CNI | You run Cilium and want flow logs and policy visibility |
| [Pixie](https://github.com/pixie-io/pixie) | Full-stack observability: L7 protocol tracing, profiling, in-cluster queries | Its own platform and in-cluster storage | You want request-level tracing without instrumentation |
| [Retina](https://github.com/microsoft/retina) | Network metrics, drops, DNS and on-demand packet captures | One DaemonSet, any CNI | You want broad network observability and packet capture on demand |

They combine well: tcplens tells you *which* workload pair has a network problem, and a packet
capture or flow log tells you *why*.

## Requirements

- Linux kernel 5.8+ with BTF (`/sys/kernel/btf/vmlinux`) — EKS, GKE, AKS, Ubuntu 22.04+,
  Debian 12+ and RHEL 9 all qualify. Linux 5.4+ and kernels without BTF work with a
  [BTFHub file](docs/features/btfhub.md)
- cgroup v2 for per-pod attribution
- Kubernetes 1.27+ (or run standalone on any Linux host)
- Three capabilities, not privileged: `CAP_BPF`, `CAP_PERFMON`, `CAP_SYS_RESOURCE`
  ([security](docs/security.md))

## Roadmap

- [x] TCP retransmit counters on a single host
- [x] RTT, connect latency, resets and connection churn (IPv4 and IPv6)
- [x] Pod and workload labels with bounded cardinality
- [x] Helm chart, Grafana dashboard and signed multi-arch releases
- [x] End-to-end tests with injected packet loss and delay, nightly kernel matrix
- [x] v0.1.0 release
- [x] DNS latency over UDP (opt-in, `--dns`)
- [x] XDP packet filter: source blocklist and per-source rate limit (opt-in, [details](docs/features/xdp.md))
- [x] Drop reasons from `skb:kfree_skb` (`tcp_drops_total{reason}`, Linux 5.17+)
- [x] OTLP metrics export
- [x] `kubectl tcplens top`: a live per-workload view in the terminal
- [x] Kernels without built-in BTF and Linux 5.4 (BTFHub files)

Ideas and votes on the roadmap are welcome in [issues](https://github.com/mehdi124/tcplens/issues).

## Documentation

| | |
| --- | --- |
| [Installation](docs/installation.md) | Helm, manifests, Prometheus, single host, upgrades |
| [Configuration](docs/configuration.md) | Every flag and Helm value |
| [Features](docs/features/) | One page per metric: what it measures, labels, example queries |
| [Metrics reference](docs/metrics.md) | Every metric, label and label value |
| [Architecture](docs/architecture.md) | Kernel programs, maps, the agent, how flows are named |
| [Grafana dashboard](docs/grafana.md) | Panels and how to read them |
| [Alerts](docs/alerts.md) | Ready-made alert rules, their thresholds and what to do when they fire |
| [Security](docs/security.md) | Capabilities, RBAC, what is collected, verifying releases |
| [Performance](docs/performance.md) | Measured overhead and what drives it |
| [Troubleshooting](docs/troubleshooting.md) | Start-up errors, missing or odd metrics |
| [Compatibility](docs/compatibility.md) | Kernels, distributions, Kubernetes versions, CNIs |

## Contributing

Contributions are welcome! Read [CONTRIBUTING.md](CONTRIBUTING.md) to get started, and please
report security issues as described in [SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE)
