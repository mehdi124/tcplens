# Connection churn

`tcplens_tcp_connections_opened_total` and `tcplens_tcp_connections_closed_total` count TCP
connections as they are established and as they end. A high open rate between two services
usually means a client opens a new connection for every request instead of reusing them, which
adds handshake latency and can exhaust ephemeral ports.

## Metrics

```
tcplens_tcp_connections_opened_total{local_addr="10.0.0.1",remote_addr="10.0.0.7",port="443",role="client"} 1520
tcplens_tcp_connections_closed_total{local_addr="10.0.0.1",remote_addr="10.0.0.7",port="443",role="client"} 1515
```

| Label | Meaning |
| --- | --- |
| `local_addr`, `remote_addr` | The two ends of the connection (in Kubernetes mode: [pod and workload labels](./kubernetes-labels.md)) |
| `port` | The service port (see [how roles are decided](./retransmits.md#how-roles-are-decided)) |
| `role` | `client` or `server` from this host's point of view ([how it is decided](./retransmits.md#how-roles-are-decided)) |

A connection between two hosts that both run tcplens is counted on both: once with
`role="client"` and once with `role="server"`.

| Counted as | When |
| --- | --- |
| opened, client side | `SYN_SENT` → `ESTABLISHED` (a `connect()` succeeded) |
| opened, server side | `SYN_RECV` → `ESTABLISHED` (a handshake completed on a listening port) |
| closed | Any established state (`ESTABLISHED`, `FIN_WAIT*`, `CLOSE_WAIT`, `LAST_ACK`, `CLOSING`) → `CLOSE` |

Failed connection attempts are not counted as opened or closed; they appear in
[connect latency](./connect-latency.md) with their result.

## Example queries

New connections per second, by client and service:

```promql
sum by (local_addr, remote_addr, port) (rate(tcplens_tcp_connections_opened_total{role="client"}[5m]))
```

Connections currently open, approximately (since the agent started):

```promql
sum by (remote_addr, port) (tcplens_tcp_connections_opened_total - tcplens_tcp_connections_closed_total)
```

Services that accept the most new connections:

```promql
topk(10, sum by (local_addr, port) (rate(tcplens_tcp_connections_opened_total{role="server"}[5m])))
```

## How it works

| | |
| --- | --- |
| Kernel hook | `sock:inet_sock_set_state` tracepoint (`tp_btf`). Fallback: `fentry/tcp_set_state` |
| Program | [`bpf/connect.bpf.c`](../../bpf/connect.bpf.c), shared with connect latency |
| Map | `connections`: per-CPU LRU hash, key = flow + event (opened or closed), value = counter |

The kernel releases a socket's local port before it reports the move to `CLOSE`; the program
reads the port from `inet_sock->inet_sport` in that case, so closes keep their port and role.

## Limits

- The open-minus-closed query is only meaningful for connections opened after the agent started.
- Connections that are evicted from the flow table between two scrapes are still counted; see
  the flow table note in [retransmits](./retransmits.md#limits).
