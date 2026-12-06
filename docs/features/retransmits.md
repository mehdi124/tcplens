# TCP retransmits

`tcplens_tcp_retransmits_total` counts every TCP segment the kernel retransmits, per flow. It is
the most direct signal of packet loss, congestion or an overloaded peer: a healthy connection
retransmits almost nothing.

## Metric

```
# TYPE tcplens_tcp_retransmits_total counter
tcplens_tcp_retransmits_total{local_addr="10.0.0.1",remote_addr="10.0.0.2",port="443",role="client",state="ESTABLISHED"} 16
```

| Label | Meaning |
| --- | --- |
| `local_addr` | Address of the socket on this host |
| `remote_addr` | Address of the peer, or `other` beyond the [peer limit](./cardinality.md) |
| `port` | The **service** port: the remote port when this host is the client, the local port when it is the server |
| `role` | `client`, `server` or `unknown` (see [how roles are decided](#how-roles-are-decided)) |
| `state` | TCP state of the socket when it retransmitted, e.g. `ESTABLISHED`, `SYN_SENT`, `FIN_WAIT1` |

In Kubernetes mode `local_addr` and `remote_addr` are replaced by
[pod and workload labels](./kubernetes-labels.md).

The client's ephemeral source port is deliberately **not** a label. Every new connection gets a
new one, so keeping it would create a new time series per connection. Flows that differ only in
the ephemeral port are added together.

Retransmits in `SYN_SENT` mean SYNs went unanswered: the peer is down, overloaded or firewalled.
Retransmits in `ESTABLISHED` mean data was lost in flight.

## Example queries

Retransmits per second, by peer and service port:

```promql
sum by (remote_addr, port) (rate(tcplens_tcp_retransmits_total[5m]))
```

The peers this host loses the most packets to:

```promql
topk(10, sum by (remote_addr) (rate(tcplens_tcp_retransmits_total[5m])))
```

Connection attempts that are not being answered:

```promql
sum by (remote_addr, port) (rate(tcplens_tcp_retransmits_total{state="SYN_SENT"}[5m])) > 0
```

## How it works

| | |
| --- | --- |
| Kernel hook | `tcp:tcp_retransmit_skb` tracepoint, attached as a BTF-enabled raw tracepoint (`tp_btf`). Fallback: `fentry/tcp_retransmit_skb` |
| Program | [`bpf/retransmit.bpf.c`](../../bpf/retransmit.bpf.c) |
| Map | `retransmits`: per-CPU LRU hash, key = flow (addresses, ports, family, state, cgroup id), value = counter |

1. The kernel calls the program each time it retransmits a segment. The program reads the
   addresses, ports and state from the socket using CO-RE, so the same binary works on every
   kernel with BTF.
2. It increments a per-CPU counter for that flow. Nothing is sent to user space per event,
   which keeps the cost per retransmit to a few hundred nanoseconds.
3. Every `--collect-interval` (5s by default) the agent reads the map, adds up the per-CPU
   values, turns cumulative values into deltas and adds them to the Prometheus counter.

`tp_btf` was chosen over a classic tracepoint because it needs neither tracefs nor the layout of
the trace record, and the record changed in Linux 6.18. The program receives the `struct sock`
pointer directly.

## How roles are decided

The agent reads the ephemeral port range from `/proc/sys/net/ipv4/ip_local_port_range` (or
`--ephemeral-range-path`). For each flow:

- local port in the range and remote port outside it: this host is the **client**, `port` is the
  remote port
- remote port in the range and local port outside it: this host is the **server**, `port` is the
  local port
- otherwise the lower port is used as the service port and `role="unknown"`

If the file cannot be read, the Linux default range `32768-60999` is used.

## Limits

- **Flow table size.** The map holds `--max-flows` flows (65536 by default). When it is full the
  least recently used flow is evicted, and its counts before eviction are kept in Prometheus. A
  flow that comes back is counted from zero again; it is never counted twice.
- **Retransmits, not lost packets.** One lost packet can cause several retransmits, and a
  spurious retransmit can happen without any loss. Use the rate as a signal, not an exact loss
  count.
- **Cardinality.** One series per (local address, peer, service port, role, state), with at most
  `--max-peers` peers per local address and idle series dropped after `--idle-timeout`. See
  [cardinality limits](./cardinality.md).
- IPv4 and IPv6 are supported. IPv4-mapped IPv6 addresses are reported as IPv4.
- With the fentry fallback, retransmits that the kernel fails to send are counted too.

## Related metrics

| Metric | Meaning |
| --- | --- |
| `tcplens_agent_bpf_program_info{program,hook,attach_type}` | Attached programs (always 1) |
| `tcplens_agent_collect_duration_seconds` | Time spent reading kernel maps |
| `tcplens_agent_collect_errors_total` | Failed map reads |
| `tcplens_agent_build_info{version,commit,goversion,platform,kernel}` | Agent build and kernel version |
