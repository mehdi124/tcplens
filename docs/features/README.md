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
