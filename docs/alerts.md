# Alerts

The Helm chart can create a `PrometheusRule` with alerts for the Prometheus Operator (for
example kube-prometheus-stack). It is off by default:

```bash
helm upgrade --install tcplens tcplens/tcplens -n tcplens --reuse-values \
  --set prometheusRule.enabled=true \
  --set prometheusRule.labels.release=kube-prometheus-stack
```

Set `prometheusRule.labels` to the labels your Prometheus selects rules by. Without the
Prometheus Operator, render the rules and load the `spec.groups` part into Prometheus:

```bash
helm template tcplens tcplens/tcplens --set prometheusRule.enabled=true \
  -s templates/prometheusrule.yaml
```

## Tuning

The defaults suit most clusters. Change them with these values:

| Value | Default | Alert |
| --- | --- | --- |
| `prometheusRule.thresholds.retransmitsPerSecond` | `5` | TcplensRetransmitRateHigh |
| `prometheusRule.thresholds.connectFailuresPerSecond` | `1` | TcplensConnectFailures |
| `prometheusRule.thresholds.dnsErrorRatio` | `0.05` | TcplensDNSErrors |
| `prometheusRule.thresholds.dnsLatencyP99Seconds` | `0.5` | TcplensDNSLatencyHigh |
| `prometheusRule.disabled` | `[]` | Names of alerts to leave out |
| `prometheusRule.extraGroups` | `[]` | Your own rule groups, added to the same PrometheusRule |

The DNS alerts only fire with [DNS latency](./features/dns.md) on (`agent.dns=true`), and
TcplensXDPDropping only with the [XDP filter](./features/xdp.md) enforcing. Without them the
alerts have no series and stay quiet.

## TcplensRetransmitRateHigh

**Fires when** established connections between two workloads retransmit more than 5 segments
per second for 10 minutes.

**What it means:** segments are lost on the way and sent again, which adds at least one round
trip of delay each time.

**What to do:**

1. Open the **Retransmits** row of the [dashboard](./grafana.md) for that pair. **Top
   retransmitting pods** shows whether one replica or all of them lose packets.
2. One pod, or the pods on one node: look at that node (its network interface, CPU, `nstat`
   counters).
3. All pods towards one peer: look at the peer (overloaded, a slow node, its own retransmits).
4. A steady low rate on a busy pair can be normal on a lossy network; raise the threshold.

## TcplensConnectFailures

**Fires when** connection attempts from one workload to another fail more than once per second
for 5 minutes. `canceled` (the client gave up) is not counted.

**What it means**, by the `result` label:

| result | Meaning |
| --- | --- |
| `refused` | The peer answered with a reset: nothing listens on that port, or the backlog is full |
| `timeout` | No answer to the SYNs: a firewall, NetworkPolicy or a peer that is down |
| `unreachable` | The kernel had no route, or an ICMP error came back |

**What to do:** check that the peer's pods are ready and listening on that port, its Service's
endpoints, and NetworkPolicies between the two. **Failed connects by peer** on the dashboard
shows when it started.

## TcplensDNSErrors

**Fires when** more than 5% of a workload's DNS queries end with `servfail`, `refused` or no
answer within 5 seconds, for 10 minutes. `nxdomain` is not an error here: search-domain
expansion produces it all the time.

**What to do:**

1. **DNS errors and timeouts by workload** on the dashboard shows which kind.
2. Timeouts: check that CoreDNS (or your DNS server) is running and not throttled, and that
   NetworkPolicies allow UDP 53 from the workload. The server's address is the
   `remote_workload` label of `tcplens_dns_timeouts_total`.
3. `servfail`: the DNS server cannot reach its upstream; look at its logs.

## TcplensDNSLatencyHigh

**Fires when** the 99th percentile DNS response time between a workload and its DNS server is
above 0.5 seconds for 10 minutes.

**What to do:** compare servers on **DNS p99 by workload and server**. If only the node's own
DNS (`host`) is slow, the upstream resolver is. If CoreDNS is slow, check its CPU limits and
replica count, and whether a client floods it (**DNS queries by workload**).

## TcplensXDPDropping

**Fires when** the XDP filter is enforcing (not in dry run) and blocks or rate limits packets
for 5 minutes. Severity `info`: dropping is the filter's job, but it should hit only the sources
you meant.

**What to do:** check **XDP blocked and rate limited by node** and the rules in the
`tcplens-xdp` ConfigMap. To stop dropping at once, set `xdp.dryRun=true`; see
[XDP filter](./features/xdp.md).

## TcplensAgentDown

**Fires when** Prometheus cannot scrape an agent for 10 minutes, so that node's metrics are
missing. The rule matches the job name the chart's ServiceMonitor creates (the release's full
name).

**What to do:** `kubectl -n tcplens get pods -o wide` for a pod that is not ready, then its logs.
Start-up errors are listed in [Troubleshooting](./troubleshooting.md).

## TcplensAgentCollectErrors

**Fires when** an agent fails to read its kernel maps for 15 minutes. Metrics from those maps
stop updating.

**What to do:** read the agent's logs for the failing map, and see
[Troubleshooting](./troubleshooting.md).
