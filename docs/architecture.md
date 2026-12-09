# Architecture

tcplens is one agent per node. Small eBPF programs count TCP events inside the kernel; the agent
reads the counts every few seconds, names both ends of each flow, and serves them as Prometheus
metrics. Nothing is copied to user space per packet or per connection.

```mermaid
flowchart LR
    subgraph kernel["Linux kernel"]
        direction TB
        hooks["TCP tracepoints<br/>(fentry fallback)"]
        progs["eBPF programs<br/>retransmit · rtt · connect · reset"]
        maps[("per-CPU LRU maps<br/>counters and log2 histograms<br/>one entry per peer and service port")]
        hooks --> progs --> maps
    end

    subgraph agent["tcplens-agent (Go)"]
        direction TB
        loader["loader<br/>BTF check, attach with fallback"]
        collector["collector<br/>read maps every 5 s, compute deltas"]
        resolver["resolver<br/>cgroup → pod, IP → workload"]
        guard["cardinality guard<br/>max peers per pod, idle expiry"]
        exporter["metrics<br/>/metrics · /healthz · /readyz"]
        loader -.-> collector
        collector --> resolver --> guard --> exporter
    end

    maps -- "map reads" --> collector
    api[("Kubernetes API<br/>pods, Services, nodes")] -- "watch" --> resolver
    cgroupfs[("/sys/fs/cgroup")] -- "walk" --> resolver
    exporter -- "scrape" --> prom["Prometheus"] --> grafana["Grafana"]
    exporter -. "OTLP push (optional)" .-> otel["OpenTelemetry collector"]
```

## Kernel side

The C sources are in [`bpf/`](../bpf/). Each feature is one object file with its own maps, built
with clang and [bpf2go](https://github.com/cilium/ebpf/tree/main/cmd/bpf2go) and committed
(`internal/bpf/*_bpfel.o`), so building the agent needs only Go.

| Program | Hook (fallback) | Map | Value |
| --- | --- | --- | --- |
| `retransmit.bpf.c` | `tcp:tcp_retransmit_skb` (`tcp_retransmit_skb`) | `retransmits` | counter |
| `rtt.bpf.c` | `tcp:tcp_probe` (`tcp_rcv_established`) | `rtt` | log2 histogram of `srtt` |
| `connect.bpf.c` | `sock:inet_sock_set_state` (`tcp_set_state`) | `connect_start`, `connect_latency`, `connections` | start time, log2 histogram, open/close counters |
| `reset.bpf.c` | `tcp:tcp_send_reset`, `tcp:tcp_receive_reset` (`tcp_send_active_reset`, `tcp_reset`) | `resets` | counter |
| `drop.bpf.c` | `skb:kfree_skb` (none; Linux 5.17+) | `drops` | counter, tagged with the kernel drop reason |
| `xdp.bpf.c` (opt-in) | XDP on `--xdp-interfaces` | `xdp_rules_v4`, `xdp_rules_v6`, `xdp_windows`, `xdp_stats` | LPM tries of block/allow rules, per-source 1-second windows, verdict counters; drops packets |
| `dns.bpf.c` (opt-in) | `net:net_dev_queue`, `net:netif_receive_skb` (raw_tp) | `dns_pending`, `dns_latency`, `dns_timeouts` | pending queries by id, log2 histogram by response code, timeout counter written by the agent |

**Attaching.** Every program first attaches to its tracepoint as a BTF-enabled raw tracepoint
(`tp_btf`): tracepoints are a stable kernel interface, and `tp_btf` needs neither tracefs nor the
trace record layout. If that fails, the same logic attaches with `fentry` to the kernel function
behind the tracepoint, and then as a plain raw tracepoint (`raw_tp`), which kernels without
built-in BTF or before 5.5 support ([kernels without BTF](./features/btfhub.md)). A feature that cannot attach at all is disabled with a warning and the
others keep running. What was attached is exported as `tcplens_agent_bpf_program_info`.

**CO-RE.** Programs read kernel structs through BTF relocations (`BPF_CORE_READ`), so one object
runs on every kernel from 5.8 that ships BTF, whatever the struct layouts. With `--kernel-btf`
the relocations use a BTF file instead of the kernel's own.

**Flow key.** Every map is keyed by the same `struct flow_key`
([`bpf/common.h`](../bpf/common.h)): local and remote address (IPv4 or IPv6), local and remote
port, a per-map tag (TCP state, connect result, open/close event, reset direction or drop reason) and the
socket's cgroup v2 id.

- **One entry per service, not per connection.** A client's local port is ephemeral, new for
  every connection, so the kernel zeroes it before counting. All connections from one pod to one
  peer and port share an entry, however many connections are opened. This keeps the maps small
  and the cost flat under connection churn (see [performance](./performance.md)).
- **Role in the kernel.** A socket is the server side if it was accepted from a listener, which
  the kernel tells by the accept backlog it inherits (`sk_max_ack_backlog`). The zeroed port
  tells user space which side the local socket is.
- **Cgroup from the socket.** Most hooks run in softirq context, where the current task has
  nothing to do with the socket, so the cgroup id is read from the socket itself
  (`sk_cgrp_data`), which records the process that created it.

**Aggregation.** Maps are per-CPU LRU hashes: a hot path updates its own CPU's value without
locks or atomics, and the least recently used flows are evicted when a map is full
(`--max-flows`, default 65,536 entries). Latencies are recorded into 24 log2 slots (1 µs to
~8 s) inside the kernel; user space only ever sees totals.

**RTT sampling.** `tcp:tcp_probe` fires on every received segment, so the RTT program records
the socket's smoothed RTT on one segment in `--rtt-sample-rate` (default 8).

## Agent

The agent is a single Go binary ([`cmd/tcplens-agent`](../cmd/tcplens-agent/)) built on
[cilium/ebpf](https://github.com/cilium/ebpf). No cgo.

| Package | Does |
| --- | --- |
| [`internal/bpf`](../internal/bpf/) | Loads the objects, sizes maps, attaches with fallback, reads maps and sums per-CPU values |
| [`internal/collector`](../internal/collector/) | Reads every map each `--collect-interval`, turns cumulative kernel values into deltas, names flows, applies the peer limit |
| [`internal/cgroup`](../internal/cgroup/) | Maps cgroup ids to pod UIDs by walking the cgroup v2 tree |
| [`internal/kube`](../internal/kube/) | Watches pods, Services and nodes; names the local pod and the remote workload |
| [`internal/cardinality`](../internal/cardinality/) | Keeps at most `--max-peers` peers per local side and releases idle ones |
| [`internal/metrics`](../internal/metrics/) | Defines every metric (the source of [the metrics reference](./metrics.md)) and keeps their series |
| [`internal/otlp`](../internal/otlp/) | Optionally pushes the same registry to an OpenTelemetry collector over OTLP |
| [`internal/server`](../internal/server/) | Serves `/metrics`, `/healthz`, `/readyz` and, if enabled, `/debug/pprof` |
| [`internal/config`](../internal/config/) | Flags and environment variables |

### Collection

Every interval (default 5 s) the collector reads each map once. Kernel values only grow while a
flow stays in its map, so the collector keeps the previous value of every entry and emits the
difference. A value lower than before means the entry was evicted and created again; it is then
counted in full. A map that fails to read is skipped for that round and counted in
`tcplens_agent_collect_errors_total`; the kernel keeps counting, so nothing is lost.

`/readyz` turns ready after the first successful collection. In Kubernetes mode collection
starts once the informer caches have synced; kernel values are cumulative, so nothing counted
before that is lost.

### Naming the ends of a flow

In **standalone** mode the ends are IP addresses (`local_addr`, `remote_addr`).

In **Kubernetes** mode:

- **Local side → pod.** The socket's cgroup id is looked up in a map built by walking the host's
  cgroup v2 tree, whose pod cgroups contain the pod UID. Unknown ids trigger a new walk (at most
  every 5 s). If the cgroup is not a pod's, the local IP is looked up among pod IPs; otherwise
  the socket belongs to `host`.
- **Remote side → workload.** The peer IP is looked up among pod IPs, Service cluster IPs and node
  addresses from informers. Pods are named by their controller (Deployment from the
  `pod-template-hash`, CronJob from the Job name), so no ReplicaSets or Jobs are watched.
  Anything else is `external` and named by its address.

Informers strip objects down to the fields the resolver uses before caching them, which keeps
memory flat on large clusters. Details: [Kubernetes labels](./features/kubernetes-labels.md).

### Bounding cardinality

Each local side (a pod, or an address in standalone mode) gets at most `--max-peers` remote
peers (default 50), first come, first served. Further peers are counted under `other`, so a port
scan or a crawler cannot create thousands of series. Peers and series without traffic for
`--idle-timeout` (default 15 min) are released, which also cleans up after pods that are gone.
Details: [cardinality limits](./features/cardinality.md).

### Exporting

Flow metrics are kept as cumulative values per label set and exported as constant Prometheus
metrics, so a scrape only reads a snapshot. Kernel histograms are exported as Prometheus
histograms with power-of-two bucket bounds (`le="2e-06"` … `le="8.388608"`).

## Deployment

The Helm chart ([`deploy/helm/tcplens`](../deploy/helm/tcplens/)) runs the agent as a DaemonSet:

- capabilities `BPF`, `PERFMON` and `SYS_RESOURCE`, not privileged; `RuntimeDefault` seccomp,
  read-only root file system, and one read-only host mount, the cgroup tree;
- read-only RBAC: `get`, `list`, `watch` on pods, Services and nodes;
- optional ServiceMonitor and Grafana dashboard ConfigMap.

See [security](./security.md) for the full model.

## What tcplens does not do

- **No payloads.** Programs read socket fields and TCP state; for dropped packets without a
  socket, the IP header. Never packet data.
- **No per-connection or per-packet events.** There is no ring buffer to user space; everything
  is aggregated in the kernel. tcplens cannot list individual connections; tools that capture
  flow logs do that.
- **No L7.** HTTP and gRPC are out of scope; tcplens stays at the TCP layer.
- **No enforcement by default.** The tracing hooks are read-only. Only the opt-in
  [XDP filter](./features/xdp.md) drops packets, and it starts in dry run.
