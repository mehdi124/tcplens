# Grafana dashboard

tcplens ships one dashboard, **tcplens: TCP health by workload**, that answers "is the network between my
workloads healthy, and if not, where is it broken?".

![tcplens dashboard with 5% packet loss injected on one server pod](./assets/grafana-dashboard.jpg)

*A kind cluster with 5% packet loss and 5 ms delay injected on one replica of `server`: the
retransmits, the `server` pair in the workload breakdown and the affected pod in the top table
show up within a minute.*

## Install

- **Helm with the Grafana sidecar** (kube-prometheus-stack, or the Grafana chart with
  `sidecar.dashboards.enabled`): `--set grafanaDashboard.enabled=true`. See
  [Installation](./installation.md#grafana).
- **Import by hand**: Dashboards → New → Import, then upload
  [`deploy/grafana/tcplens.json`](../deploy/grafana/tcplens.json) and pick your Prometheus data
  source.

The dashboard is built for Grafana 10 or newer and agents in Kubernetes mode. Its uid is
`tcplens-overview`, so links to it keep working across re-imports.

## Variables

| Variable | Filters | Notes |
| --- | --- | --- |
| Data source | the Prometheus to query | |
| Namespace | `local_namespace` | Multi-select; all by default |
| Workload | `local_workload` | Workloads of the selected namespaces, including `host` |
| Peer | `remote_workload` | Workloads, Services, nodes and external addresses the selection talks to |

Every panel follows the variables, except the **Agent** row, which always shows every agent.

## Panels

### Overview

Four numbers for the selection, colored when they need a look: **Retransmits** per second,
**Failed connects** per second, **Connect p99** and **Resets** per second.

### Retransmits

| Panel | What to look for |
| --- | --- |
| Retransmits by workload pair | Which pair loses packets. A healthy network stays near zero; a constant rate on one pair points at one path, node or peer |
| Retransmits by TCP state | `SYN_SENT`: SYNs go unanswered (peer down, firewall, full backlog). `ESTABLISHED`: data is lost on the way (congestion, a bad link, an overloaded node) |
| Top retransmitting pods | The replicas behind the problem, with the peer they lose packets to. One pod out of many means a node or that pod; all pods means the peer |

### Latency

| Panel | What to look for |
| --- | --- |
| RTT p50 / p99 by workload pair | Network round-trip time of established connections. A gap between p50 and p99 means queueing somewhere |
| Connect p99 by workload pair | Time for the TCP handshake. Slow connects with normal RTT usually mean a full accept queue on the server |
| Connect results | Attempts per second by result: `ok`, `refused`, `timeout`, `unreachable`, `canceled`, `error` |
| Failed connects by peer | Who fails to reach whom, and how. `refused`: nothing listens; `timeout`: packets are dropped |

### Connections

| Panel | What to look for |
| --- | --- |
| Connections opened by workload pair | New connections per second. A high rate to one peer often means a client without connection pooling |
| Resets by direction | `sent`: this side aborted connections; `received`: the peer did |
| Top external peers | Addresses outside the cluster that the selection connects to most |
| Peers over the limit | Workloads whose traffic is partly counted as `other` because they reached `--max-peers`. Empty is normal; see [cardinality](./features/cardinality.md) |

### Drops

Needs Linux 5.17 or newer on the nodes; see [TCP drops](./features/drops.md).

| Panel | What to look for |
| --- | --- |
| Drops by reason | Why the kernel drops TCP packets. A steady `no_socket` rate is normal on hosts reachable from outside (scans); `netfilter_drop` means a firewall or NetworkPolicy; backlog and memory reasons mean a receiver that cannot keep up |
| Drops by workload pair | Which workloads the dropped packets were addressed to (left) and came from (right) |

### DNS

Needs [DNS latency](./features/dns.md) on the agents (`agent.dns=true`).

| Panel | What to look for |
| --- | --- |
| DNS p99 by workload and server | Slow DNS servers. In-cluster DNS usually answers in a few milliseconds; the node's own resolver (`host`) talks to upstream servers and is slower |
| DNS responses by code | `nxdomain` is normal with Kubernetes search domains; `servfail` means the server failed |
| DNS errors and timeouts by workload | Workloads whose queries fail or get no answer within 5 seconds |
| DNS queries by workload | Query rate per client, answered and unanswered. A busy client may lack a DNS cache |

### XDP filter

Needs the [XDP filter](./features/xdp.md). These panels show every agent and ignore the
variables.

| Panel | What to look for |
| --- | --- |
| XDP mode, XDP rules | `Dry run` or `Enforcing`, and how many rules are loaded |
| XDP blocked, XDP rate limited | Packets per second that matched a block rule or went over the rate limit. In dry run they were passed |
| XDP packets by verdict | All packets the filter saw, by verdict |
| XDP blocked and rate limited by node | The nodes and interfaces the dropped traffic was aimed at |

### Agent

**Agents** reporting (should equal your node count), **Attached programs**, **Collect errors**
per second (should be zero) and the largest **Agent memory**.

## Alerts

The dashboard has no alert rules of its own. The chart can create them as a PrometheusRule
(`prometheusRule.enabled=true`); see [Alerts](./alerts.md) for each rule and what to do when it
fires.

## Changing the dashboard

[`deploy/grafana/tcplens.json`](../deploy/grafana/tcplens.json) is the source. After editing
it in Grafana, export it with "Export for sharing externally" off, replace the file and run
`make manifests` to copy it into the chart.
