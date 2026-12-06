# Connect latency

`tcplens_tcp_connect_duration_seconds` is a histogram of how long outgoing TCP connections take
to set up, from `connect()` to the end of the handshake, labelled with the outcome. It shows slow
handshakes, refused connections and connection timeouts without touching the client.

## Metric

```
# TYPE tcplens_tcp_connect_duration_seconds histogram
tcplens_tcp_connect_duration_seconds_bucket{local_addr="10.0.0.1",remote_addr="10.0.0.7",port="443",result="ok",le="0.001024"} 97
tcplens_tcp_connect_duration_seconds_count{local_addr="10.0.0.1",remote_addr="10.0.0.7",port="443",result="ok"} 100
tcplens_tcp_connect_duration_seconds_count{local_addr="10.0.0.1",remote_addr="10.0.0.7",port="8080",result="refused"} 3
```

| Label | Meaning |
| --- | --- |
| `local_addr` | Address the connection was made from (in Kubernetes mode: [pod and workload labels](./kubernetes-labels.md)) |
| `remote_addr`, `port` | The address and port being connected to |
| `result` | How the attempt ended, see below |

There is no `role` label: this host is always the client.

| `result` | Meaning | Kernel error |
| --- | --- | --- |
| `ok` | Handshake completed | — |
| `refused` | The peer answered with a reset: nothing listens on the port, or a firewall rejects it | `ECONNREFUSED` |
| `timeout` | No answer after all SYN retries | `ETIMEDOUT` |
| `unreachable` | An ICMP error said the network or host cannot be reached | `ENETUNREACH`, `EHOSTUNREACH` |
| `canceled` | The application closed the socket before the handshake finished | none |
| `error` | Any other error | other |

For failed attempts the duration is the time until the kernel gave up, which for `timeout` is
the full SYN retry period (about 2 minutes with default settings).

## Example queries

p99 connect latency per destination:

```promql
histogram_quantile(0.99, sum by (remote_addr, port, le) (
  rate(tcplens_tcp_connect_duration_seconds_bucket{result="ok"}[5m])))
```

Failed connection attempts per second, by reason:

```promql
sum by (remote_addr, port, result) (rate(tcplens_tcp_connect_duration_seconds_count{result!="ok"}[5m]))
```

Share of connects that fail:

```promql
sum(rate(tcplens_tcp_connect_duration_seconds_count{result!="ok"}[5m]))
  /
sum(rate(tcplens_tcp_connect_duration_seconds_count[5m]))
```

## How it works

| | |
| --- | --- |
| Kernel hook | `sock:inet_sock_set_state` tracepoint (`tp_btf`). Fallback: `fentry/tcp_set_state` |
| Program | [`bpf/connect.bpf.c`](../../bpf/connect.bpf.c) |
| Maps | `connect_start` (socket → start time), `connect_latency` (flow + result → log2 histogram) |

1. When a socket enters `SYN_SENT` the program stores the time, keyed by the socket.
2. When it leaves `SYN_SENT` the program computes the duration and records it. If the new state
   is `ESTABLISHED` the result is `ok`; if it is `CLOSE` the result comes from the socket's error
   (`sk_err`).
3. The flow key is built at that point, because the kernel only picks the source port after
   entering `SYN_SENT`.

Server-side handshakes are not measured; accepted connections are counted in
[connection churn](./connections.md).

## Limits

- Connections started before the agent was running have no start time, so their duration is not
  recorded (they are still counted as opened).
- Buckets are powers of two, so quantiles are approximate.
- Connects that fail before a SYN is sent (for example `EADDRNOTAVAIL` when the ephemeral port
  range is exhausted) never enter `SYN_SENT` and are not seen.
