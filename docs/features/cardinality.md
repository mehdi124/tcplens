# Cardinality limits

Every Prometheus series costs memory in the agent, in Prometheus and in every dashboard query.
A metric labeled by peer can have an unbounded number of series: a host that is port-scanned,
a crawler or a gateway talking to thousands of addresses would create one series per address.
tcplens bounds this in two ways: a **peer limit** per source, and an **idle timeout** for series.

## Peer limit

Each local side of a flow (a pod in Kubernetes mode, a local address in standalone mode) is
labeled with at most `--max-peers` remote peers, 50 by default. Traffic with any further peer
is still counted, under the peer `other`:

```
# Kubernetes mode
tcplens_tcp_connect_duration_seconds_count{local_pod="crawler-6f7d9-x2x4z",remote_workload="other",remote_kind="other",result="ok",...} 9512

# standalone mode
tcplens_tcp_connect_duration_seconds_count{local_addr="10.0.0.5",remote_addr="other",result="refused",...} 9950
```

How slots are given out:

- A peer takes a free slot the first time it is seen and keeps it while it has traffic.
- A peer seen while every slot of its source is taken is counted as `other`.
- A slot is released when its peer has had no traffic for `--idle-timeout`.

So the labeled peers are the first `--max-peers` among those currently active. A burst of new
peers, such as a scan of 10,000 addresses, can only take the free slots: peers that already
have a slot keep it, and dashboards for them keep working during the scan.

In Kubernetes mode a peer is a workload, a Service, a node or an external IP address (see
[Kubernetes labels](./kubernetes-labels.md)). Most pods talk to far fewer than 50 workloads, so
the limit usually only collapses external addresses.

The upper bound of series per metric is roughly:

```
local pods (or addresses) × (max-peers + 1) × service ports × roles × states, results or directions
```

### Example queries

Sources that hit the limit, which may need a higher `--max-peers`:

```promql
sum by (local_namespace, local_workload) (rate(tcplens_tcp_connections_opened_total{remote_workload="other"}[5m])) > 0
```

Share of retransmits to peers outside the limit:

```promql
sum(rate(tcplens_tcp_retransmits_total{remote_workload="other"}[5m]))
  / sum(rate(tcplens_tcp_retransmits_total[5m]))
```

In standalone mode use `remote_addr="other"` instead of `remote_workload="other"`.

## Idle timeout

Pods come and go: every rollout creates new pod names, and every new pod name creates new
series. A series that has not changed for `--idle-timeout` (15 minutes by default) is removed
from `/metrics`, which keeps the agent's memory bounded on busy nodes.

When traffic resumes the series starts again from zero. Prometheus treats this like a counter
reset, so `rate()` and `increase()` stay correct. A side effect: a counter that does not move,
such as the retransmits of a perfectly healthy connection, disappears after the timeout instead
of staying at a constant value. Queries that need a value even then can use `or vector(0)`.

## Configuration

| Flag | Default | Description |
| --- | --- | --- |
| `--max-peers` | `50` | Peers labeled per local pod or address; `0` disables the limit |
| `--idle-timeout` | `15m` | Drop series and release peer slots after this long without traffic; at least twice `--collect-interval` |

## Limits

- The limit applies per local side, so the total number of series still grows with the number
  of pods on the node. Pods per node are limited by Kubernetes (110 by default).
- The kernel maps are bounded separately by `--max-flows`; see [retransmits](./retransmits.md#limits).
- Which peers get a slot depends on the order they were first seen, not on their traffic
  volume. A peer that starts talking during a scan may be counted as `other` until a slot is free.
