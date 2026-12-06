# tcplens Helm chart

Runs the [tcplens](https://github.com/mehdi124/tcplens) eBPF agent on every node as a DaemonSet.
It exports Prometheus metrics for TCP retransmits, round-trip time, connect latency, resets and
connection churn, labeled by pod and workload.

## Install

```bash
helm repo add tcplens https://mehdi124.github.io/tcplens
helm install tcplens tcplens/tcplens -n tcplens --create-namespace
```

With the Prometheus Operator and the Grafana dashboard sidecar (for example kube-prometheus-stack):

```bash
helm install tcplens tcplens/tcplens -n tcplens --create-namespace \
  --set serviceMonitor.enabled=true \
  --set serviceMonitor.labels.release=kube-prometheus-stack \
  --set grafanaDashboard.enabled=true
```

## Requirements

- Kubernetes 1.27+
- Linux 5.8+ nodes with BTF (`/sys/kernel/btf/vmlinux`) and cgroup v2

## What it creates

| Resource | Purpose |
| --- | --- |
| DaemonSet | One agent per node, with `CAP_BPF`, `CAP_PERFMON` and `CAP_SYS_RESOURCE`, not privileged, read-only root file system |
| ServiceAccount, ClusterRole, ClusterRoleBinding | `get`, `list` and `watch` on pods, Services and nodes, nothing else |
| Service (headless) | Scrape target for the ServiceMonitor |
| ServiceMonitor | Optional, `serviceMonitor.enabled` |
| ConfigMap | Optional Grafana dashboard, `grafanaDashboard.enabled` |

The agent mounts the host's `/sys/fs/cgroup` read-only to find the pod of each socket.

## Values

| Key | Default | Description |
| --- | --- | --- |
| `image.repository` | `ghcr.io/mehdi124/tcplens` | Image repository |
| `image.tag` | `v` + chart `appVersion` | Image tag |
| `image.pullPolicy` | `IfNotPresent` | Image pull policy |
| `imagePullSecrets` | `[]` | Secrets for a private registry |
| `agent.collectInterval` | `5s` | How often kernel maps are read |
| `agent.maxFlows` | `65536` | Flows tracked per kernel map |
| `agent.maxPeers` | `50` | Remote peers labeled per local pod; the rest are `other`. `0` disables the limit |
| `agent.idleTimeout` | `15m` | Drop series and release peer slots after this long without traffic |
| `agent.rttSampleRate` | `8` | Sample the RTT of one received segment in N; `0` disables RTT |
| `agent.attachMode` | `auto` | Kernel hook type: `auto`, `tp_btf` or `fentry` |
| `agent.logLevel` | `info` | `debug`, `info`, `warn` or `error` |
| `agent.enablePprof` | `false` | Serve Go profiling endpoints |
| `agent.port` | `9890` | Port of the metrics and health endpoints |
| `agent.extraArgs` | `[]` | Extra command line flags |
| `agent.extraEnv` | `[]` | Extra environment variables |
| `serviceAccount.create` | `true` | Create a service account |
| `serviceAccount.name` | `""` | Name of the service account |
| `serviceAccount.annotations` | `{}` | Service account annotations |
| `rbac.create` | `true` | Create the ClusterRole and binding |
| `podAnnotations`, `podLabels` | `{}` | Extra pod metadata |
| `prometheusScrapeAnnotations` | `true` | Add `prometheus.io/scrape` annotations to the pods |
| `securityContext` | capabilities only | Container security context |
| `podSecurityContext` | `{}` | Pod security context |
| `resources` | 50m CPU, 64Mi request, 256Mi limit | Container resources |
| `priorityClassName` | `""` | Priority class, for example `system-node-critical` |
| `nodeSelector` | `kubernetes.io/os: linux` | Node selector |
| `tolerations` | tolerate everything | Tolerations; the default runs on every node |
| `affinity` | `{}` | Affinity rules |
| `updateStrategy` | rolling, 1 unavailable | DaemonSet update strategy |
| `hostCgroupPath` | `/sys/fs/cgroup` | Host path of the cgroup v2 file system |
| `service.enabled` | `true` | Create the headless Service |
| `serviceMonitor.enabled` | `false` | Create a ServiceMonitor |
| `serviceMonitor.interval` | `30s` | Scrape interval |
| `serviceMonitor.scrapeTimeout` | `10s` | Scrape timeout |
| `serviceMonitor.labels` | `{}` | Labels your Prometheus selects, for example `release` |
| `serviceMonitor.relabelings`, `metricRelabelings` | `[]` | Extra relabelings |
| `grafanaDashboard.enabled` | `false` | Create the Grafana dashboard ConfigMap |
| `grafanaDashboard.namespace` | release namespace | Namespace of the ConfigMap |
| `grafanaDashboard.labels` | `grafana_dashboard: "1"` | Labels the Grafana sidecar selects |
| `grafanaDashboard.annotations` | `{}` | Annotations, for example the sidecar folder |

Unknown keys and invalid values are rejected by `values.schema.json`.

See the [configuration guide](https://github.com/mehdi124/tcplens/blob/main/docs/configuration.md)
for every agent flag.
