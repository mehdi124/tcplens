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
new one, so keeping it would create a new time series per connection. The kernel programs drop
it before they count, so flows that differ only in the ephemeral port share one map entry.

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

The kernel programs decide the role of every socket from its accept backlog: `listen()` sets
it on a listening socket, every socket that `accept()` returns is a copy that keeps it, and a
socket opened with `connect()` never has one. So:

- a socket with a backlog is the **server**, and `port` is its local port
- any other socket is the **client**, and `port` is the remote port

This works for servers on any port, including ports inside the ephemeral range and ports the
kernel picked (listening on port 0). The client's port is then zeroed in the kernel, before
the flow is counted.

The agent still accepts flows with both ports set and classifies them by the ephemeral port
range (`--ephemeral-range-path`), reporting `role="unknown"` when the ports do not tell. The
current kernel programs never produce such flows, so `unknown` does not appear in practice.

## Limits

- **Flow table size.** The map holds `--max-flows` flows (65536 by default): one per local
  address, peer address, service port and state, not one per connection. When it is full the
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
