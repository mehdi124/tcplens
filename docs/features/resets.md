# TCP resets

`tcplens_tcp_resets_total` counts TCP resets (RST segments) sent and received, per flow. A reset
aborts a connection immediately: a peer that crashed or restarted, a load balancer that dropped
idle connections, a connection refused, or an application that closed a socket with unread data.

## Metric

```
tcplens_tcp_resets_total{local_addr="10.0.0.1",remote_addr="10.0.0.7",port="443",role="client",direction="received"} 12
```

| Label | Meaning |
| --- | --- |
| `local_addr`, `remote_addr` | The two ends of the connection (in Kubernetes mode: [pod and workload labels](./kubernetes-labels.md)) |
| `port` | The service port (see [how roles are decided](./retransmits.md#how-roles-are-decided)) |
| `role` | `client`, `server` or `unknown` |
| `direction` | `sent`: this host reset the connection; `received`: the peer did |

A refused connection shows up as a received reset on the client (and as
`result="refused"` in [connect latency](./connect-latency.md)).

## Example queries

Peers that reset connections to this host:

```promql
sum by (remote_addr, port) (rate(tcplens_tcp_resets_total{direction="received"}[5m]))
```

Services on this host that abort connections:

```promql
sum by (local_addr, port) (rate(tcplens_tcp_resets_total{direction="sent", role="server"}[5m]))
```

Resets per new connection, a sign of connections being killed rather than closed:

```promql
sum by (remote_addr) (rate(tcplens_tcp_resets_total[5m]))
  /
sum by (remote_addr) (rate(tcplens_tcp_connections_opened_total[5m]))
```

## How it works

| | |
| --- | --- |
| Kernel hooks | `tcp:tcp_send_reset` and `tcp:tcp_receive_reset` tracepoints (`tp_btf`). Fallbacks: `fentry/tcp_send_active_reset` and `fentry/tcp_reset` |
| Program | [`bpf/reset.bpf.c`](../../bpf/reset.bpf.c) |
| Map | `resets`: per-CPU LRU hash, key = flow + direction, value = counter |

## Limits

- Resets the kernel sends in reply to a segment that matches no socket (for example a SYN to a
  closed port) have no socket and are not counted on the sending host.
- With the fentry fallback, only resets a socket sends on its own (abort, `SO_LINGER` 0, close
  with unread data) are counted as sent; resets sent in reply to unexpected segments are not.
