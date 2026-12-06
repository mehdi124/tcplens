# Round-trip time

`tcplens_tcp_rtt_seconds` is a histogram of the round-trip time the kernel measures on
established TCP connections. It is the network latency between two hosts as TCP itself sees it,
including queueing on the path, without any probe traffic.

## Metric

```
# TYPE tcplens_tcp_rtt_seconds histogram
tcplens_tcp_rtt_seconds_bucket{local_addr="10.0.0.1",remote_addr="10.0.0.2",port="5432",role="client",le="0.002048"} 812
tcplens_tcp_rtt_seconds_sum{local_addr="10.0.0.1",remote_addr="10.0.0.2",port="5432",role="client"} 1.37
tcplens_tcp_rtt_seconds_count{local_addr="10.0.0.1",remote_addr="10.0.0.2",port="5432",role="client"} 1024
```

| Label | Meaning |
| --- | --- |
| `local_addr`, `remote_addr` | The two ends of the connection (in Kubernetes mode: [pod and workload labels](./kubernetes-labels.md)) |
| `port` | The service port (see [how roles are decided](./retransmits.md#how-roles-are-decided)) |
| `role` | `client`, `server` or `unknown` |

Buckets are powers of two from 2 µs to ~8.4 s (`le="2e-06"`, `"4e-06"`, ... `"8.388608"`, `"+Inf"`).
They are coarse at the top end, so use the sum and count for the mean and `histogram_quantile`
for a rough distribution.

## Example queries

Mean RTT to each peer:

```promql
sum by (remote_addr) (rate(tcplens_tcp_rtt_seconds_sum[5m]))
  /
sum by (remote_addr) (rate(tcplens_tcp_rtt_seconds_count[5m]))
```

p99 RTT per service port:

```promql
histogram_quantile(0.99, sum by (port, le) (rate(tcplens_tcp_rtt_seconds_bucket[5m])))
```

Connections whose RTT jumped compared with yesterday:

```promql
(sum by (remote_addr) (rate(tcplens_tcp_rtt_seconds_sum[10m])) / sum by (remote_addr) (rate(tcplens_tcp_rtt_seconds_count[10m])))
  > 2 *
(sum by (remote_addr) (rate(tcplens_tcp_rtt_seconds_sum[10m] offset 1d)) / sum by (remote_addr) (rate(tcplens_tcp_rtt_seconds_count[10m] offset 1d)))
```

## How it works

| | |
| --- | --- |
| Kernel hook | `tcp:tcp_probe` tracepoint (`tp_btf`), fired for every segment received on an established connection. Fallback: `fentry/tcp_rcv_established` |
| Program | [`bpf/rtt.bpf.c`](../../bpf/rtt.bpf.c) |
| Map | `rtt`: per-CPU LRU hash, key = flow, value = log2 histogram |

On a sampled segment the program reads `tcp_sock->srtt_us`, the kernel's smoothed RTT (an
exponentially weighted average of recent measurements, the same value `ss -i` shows as `rtt`),
and adds it to the flow's histogram. Nothing leaves the kernel per packet.

### Sampling

Receiving segments is the hottest path tcplens hooks, so only one segment in
`--rtt-sample-rate` (default 8) is sampled, picked at random. Busy connections still get many
samples per scrape; idle ones get few. Set `--rtt-sample-rate 1` to sample every segment, or
`0` to turn RTT off completely (the program is then not loaded).

Because samples are taken per received segment, a connection that receives more data contributes
more samples to its series.

## Accuracy

The kernel test suite adds a known delay on loopback with `tc netem` and checks that the mean of
the histogram is within 20% of the round-trip time the test application measures itself. In
practice it is within a few percent.

## Limits

- Only established connections are measured. Handshake latency is in
  [connect latency](./connect-latency.md).
- The smoothed RTT reacts to changes over several round trips, so very short spikes are damped.
- Flows share the `--max-flows` limit with the other features' maps (each map has its own
  table of that size).
