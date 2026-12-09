# kubectl tcplens top

A kubectl plugin that answers "which workload is having TCP trouble right now?" without
Prometheus or Grafana. It reads every tcplens agent directly and prints per-second rates per
local workload (or pod) and peer:

```console
$ kubectl tcplens top -n shop
measuring for 10s...
3 agents, rates over 10s, 14:02:31

NAMESPACE  WORKLOAD  PEER                       RETRANS/s  RESETS/s  DROPS/s  CONN/s  FAILED/s     RTT  CONNECT
     shop  checkout  payments (service)              4.20         -        -      12      0.30  21.4ms    1.2ms
     shop  frontend  checkout (service)                 -      0.10        -      35         -   340µs    180µs
     shop  checkout  203.0.113.7 (external)          0.40         -     0.10    0.20         -  88.0ms   90.1ms
```

## Install

Download `kubectl-tcplens_<version>_<os>_<arch>` from the
[releases](https://github.com/mehdi124/tcplens/releases), put `kubectl-tcplens` on the `PATH`
and kubectl finds it as `kubectl tcplens`. From source:

```bash
go install github.com/mehdi124/tcplens/cmd/kubectl-tcplens@latest
```

## How it works

1. Lists the running agent pods (`--agent-namespace`, `--selector`).
2. Reads `/metrics` of each through the API server's pod proxy
   (`/api/v1/namespaces/<ns>/pods/<pod>:<port>/proxy/metrics`), so no port-forward, Service
   or Prometheus is needed. The port is the agent container's port named `metrics`.
3. Reads them again `--interval` later and turns the change of every counter into a rate per
   second. Counters that went down (an agent restarted) count from zero.
4. Adds up the series of all agents and both roles per local workload and peer.

An agent that cannot be read is reported as a warning on stderr; the table is built from the
others.

| Column | From | Meaning |
| --- | --- | --- |
| `RETRANS/s` | `tcplens_tcp_retransmits_total` | Retransmitted segments per second |
| `RESETS/s` | `tcplens_tcp_resets_total` | Resets sent plus received per second |
| `DROPS/s` | `tcplens_tcp_drops_total` | Packets the kernel dropped per second (Linux 5.17+) |
| `CONN/s` | `tcplens_tcp_connections_opened_total` | New connections per second |
| `FAILED/s` | `tcplens_tcp_connect_duration_seconds{result!="ok"}` | Failed connects per second |
| `RTT` | `tcplens_tcp_rtt_seconds` | Mean smoothed RTT of the samples in the interval |
| `CONNECT` | `tcplens_tcp_connect_duration_seconds{result="ok"}` | Mean connect time in the interval |

`-` means nothing was measured. Rows without any activity in the interval are left out.

## Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `-n`, `--namespace` | all | Only rows whose local side is in this namespace |
| `--by` | `workload` | Local side of a row: `workload` or `pod` |
| `--sort` | `retransmits` | Column to sort by, highest first: `retransmits`, `resets`, `drops`, `connections`, `failed`, `rtt`, `connect` |
| `--limit` | `20` | Rows to print; `0` prints all |
| `--interval` | `10s` | Time between the two reads; at least `5s` |
| `-w`, `--watch` | off | Refresh every interval until interrupted |
| `--agent-namespace` | `tcplens` | Namespace tcplens is installed in |
| `--selector` | `app.kubernetes.io/name=tcplens` | Label selector of the agent pods |
| `--kubeconfig`, `--context` | kubectl's | Which cluster to read |

Against agents in standalone mode (no Kubernetes labels) rows show addresses instead of
workloads.

## Permissions

The plugin needs only this, in the agent namespace:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: tcplens-top
  namespace: tcplens
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["list"]
  - apiGroups: [""]
    resources: ["pods/proxy"]
    verbs: ["get"]
```

`pods/proxy` lets the holder send any HTTP GET to the tcplens pods, which serve only
`/metrics`, `/healthz` and `/readyz`. Bind the Role to the people or groups who should see
the view. Cluster admins already have it.

## Limits

- Rates come from two reads, so the first table appears after one interval. For history and
  alerting use Prometheus and the [Grafana dashboard](../grafana.md).
- The agent updates its metrics from the kernel every 5 seconds (`--collect-interval`), which
  is why intervals below 5 seconds are refused: both reads could fall between two updates and
  show nothing. Short intervals give jumpy rates; with a longer `--collect-interval` on the
  agents, use an `--interval` at least that long.
- Peers beyond `--max-peers` per workload show as `other`, as in the metrics
  ([cardinality limits](./cardinality.md)).
- Reading through the API server adds load proportional to the number of nodes; every read is
  one proxied request per agent.
