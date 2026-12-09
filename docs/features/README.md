# Features

Each feature has one page here describing what it measures, which kernel hook it uses, the metrics
it exports, example PromQL queries and known limits.

| Feature | Metric | Kernel hook (fallback) |
| --- | --- | --- |
| [TCP retransmits](./retransmits.md) | `tcplens_tcp_retransmits_total` | `tcp:tcp_retransmit_skb` (`tcp_retransmit_skb`) |
| [Round-trip time](./rtt.md) | `tcplens_tcp_rtt_seconds` | `tcp:tcp_probe` (`tcp_rcv_established`) |
| [Connect latency](./connect-latency.md) | `tcplens_tcp_connect_duration_seconds` | `sock:inet_sock_set_state` (`tcp_set_state`) |
| [Connection churn](./connections.md) | `tcplens_tcp_connections_opened_total`, `tcplens_tcp_connections_closed_total` | `sock:inet_sock_set_state` (`tcp_set_state`) |
| [TCP resets](./resets.md) | `tcplens_tcp_resets_total` | `tcp:tcp_send_reset`, `tcp:tcp_receive_reset` (`tcp_send_active_reset`, `tcp_reset`) |
| [TCP drops](./drops.md) | `tcplens_tcp_drops_total` | `skb:kfree_skb` (none; Linux 5.17+) |
| [DNS latency](./dns.md) (opt-in) | `tcplens_dns_request_duration_seconds`, `tcplens_dns_timeouts_total` | `net:net_dev_queue`, `net:netif_receive_skb` (raw_tp) |

Exporting:

| Page | What it covers |
| --- | --- |
| [OTLP export](./otlp.md) | Pushing the same metrics to an OpenTelemetry collector |

Acting on traffic (opt-in):

| Page | What it covers |
| --- | --- |
| [XDP packet filter](./xdp.md) | Source blocklist and per-source rate limit on node interfaces; the only feature that drops packets |
| [kubectl tcplens top](./top.md) | A live per-workload view in the terminal, read from the agents |

How flows are labeled:

| Page | What it covers |
| --- | --- |
| [Kubernetes labels](./kubernetes-labels.md) | Pod, workload, Service and node labels instead of IP addresses |
| [Cardinality limits](./cardinality.md) | The per-source peer limit, the `other` peer and the idle timeout |

Running on:

| Page | What it covers |
| --- | --- |
| [Kernels without BTF](./btfhub.md) | BTFHub files, raw tracepoints and Linux 5.4 |

## Labels

Every flow metric describes the two ends of a connection plus a service port and a role. Which
labels describe the ends depends on the mode:

| Mode | Local side | Remote side |
| --- | --- | --- |
| Standalone (default outside Kubernetes) | `local_addr` | `remote_addr` |
| Kubernetes (default in a pod) | `local_namespace`, `local_pod`, `local_workload` | `remote_namespace`, `remote_workload`, `remote_kind` |

The examples on the feature pages use standalone labels; in Kubernetes mode replace them with the
labels above. Each local side is labeled with at most `--max-peers` peers, the rest are counted
under `other` (see [cardinality limits](./cardinality.md)).

## Hooks and fallbacks

Every program first attaches to a kernel tracepoint as a BTF-enabled raw tracepoint (`tp_btf`):
tracepoints are a stable interface, and `tp_btf` needs neither tracefs nor the trace record
layout. If that fails, the agent attaches the same logic with `fentry` to the kernel function
that raises the tracepoint. `--attach-mode` forces one type (`tp_btf` or `fentry`).

A feature that cannot be attached at all is disabled with a warning in the log; the others keep
working. The attached programs are exported as:

```
tcplens_agent_bpf_program_info{program="handle_tcp_probe",hook="tcp:tcp_probe",attach_type="tp_btf"} 1
```

All features support IPv4 and IPv6. IPv4 clients of dual-stack IPv6 sockets are reported with
plain IPv4 addresses.
