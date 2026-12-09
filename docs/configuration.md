# Configuration

The agent is configured with command line flags or environment variables; the Helm chart sets
them from its values. The defaults fit most clusters: the values you are most likely to change
are `--max-peers` and the Prometheus integration of the chart.

## Flags

Every flag can also be set with an environment variable: upper case, dashes as underscores and
the prefix `TCPLENS_`, so `--max-flows` becomes `TCPLENS_MAX_FLOWS`. A flag given on the command
line wins over the environment.

### Collection

| Flag | Default | Description |
| --- | --- | --- |
| `--collect-interval` | `5s` | How often kernel maps are read (minimum `100ms`). Shorter intervals give fresher metrics at a little more CPU |
| `--max-flows` | `65536` | Flows tracked per kernel map (1024 to 4194304). When a map is full the least recently used flow is evicted; raise it on nodes with very many concurrent peers |
| `--rtt-sample-rate` | `8` | Sample the RTT of one received segment in N; `1` samples every segment, `0` disables RTT ([details](./features/rtt.md)) |
| `--attach-mode` | `auto` | Kernel hook type: `auto` (BTF tracepoints, falling back to fentry, then raw tracepoints), `tp_btf`, `fentry` or `raw_tp` |
| `--dns` | `false` | Measure DNS request latency over UDP ([details](./features/dns.md)) |
| `--xdp-interfaces` | | Attach the [XDP filter](./features/xdp.md) to these interfaces (comma separated); empty disables it |
| `--xdp-rules` | | XDP rules file, reloaded when it changes |
| `--xdp-rate-limit` | `0` | XDP: packets per second per source address; `0` disables |
| `--xdp-dry-run` | `false` | XDP: count what would be dropped, drop nothing |
| `--kernel-btf` | | BTF file of the running kernel, or a directory of `<kernel release>.btf` files, for kernels without BTF ([details](./features/btfhub.md)) |
| `--ephemeral-range-path` | `/proc/sys/net/ipv4/ip_local_port_range` | File with the local ephemeral port range; only a fallback, the kernel programs tell clients from servers |

### Labels and cardinality

| Flag | Default | Description |
| --- | --- | --- |
| `--kubernetes` | `auto` | Label flows by pod and workload: `auto` (when running in a pod, or with `--kubeconfig`), `true` or `false` ([details](./features/kubernetes-labels.md)) |
| `--kubeconfig` | | kubeconfig file for Kubernetes mode; empty uses the pod's service account |
| `--cgroup-root` | `/sys/fs/cgroup` | Mount point of the host's cgroup v2 file system, used to find the pod of each socket |
| `--max-peers` | `50` | Remote peers labeled per local pod or address; the rest are labeled `other`. `0` disables the limit ([details](./features/cardinality.md)) |
| `--idle-timeout` | `15m` | Drop series and release peer slots after this long without traffic; at least twice `--collect-interval` |

### Server and logging

| Flag | Default | Description |
| --- | --- | --- |
| `--listen-address` | `:9890` | Address of the HTTP server |
| `--metrics-path` | `/metrics` | Path where metrics are served |
| `--log-level` | `info` | `debug`, `info`, `warn` or `error`. Logs are JSON on stderr |
| `--enable-pprof` | `false` | Serve Go profiling endpoints under `/debug/pprof/` |
| `--version` | | Print version information and exit |

### OTLP export

Off unless an endpoint is set. See [OTLP export](./features/otlp.md).

| Flag | Default | Description |
| --- | --- | --- |
| `--otlp-endpoint` | | Collector to push to: `host:port` or a URL such as `http://otel-collector:4318`. Empty uses `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` or `OTEL_EXPORTER_OTLP_ENDPOINT`; if those are empty too, export is off |
| `--otlp-protocol` | | `grpc` or `http/protobuf`. Empty uses `OTEL_EXPORTER_OTLP_METRICS_PROTOCOL`, then `OTEL_EXPORTER_OTLP_PROTOCOL`, then `http/protobuf` |
| `--otlp-insecure` | `false` | Send without TLS to a `host:port` endpoint (URLs choose by their scheme) |
| `--otlp-headers` | | Headers sent with every export: `key=value,key2=value2` |
| `--otlp-interval` | `30s` | How often metrics are pushed (at least `1s`) |

The standard `OTEL_EXPORTER_OTLP_*` variables for certificates, compression and timeouts, and
`OTEL_RESOURCE_ATTRIBUTES`, are honored too.

Invalid values stop the agent at startup with a message naming the flag or variable, for
example `max flows 10 must be between 1024 and 4194304`.

### HTTP endpoints

| Path | Description |
| --- | --- |
| `/metrics` | Prometheus and OpenMetrics text format |
| `/healthz` | `200 ok` while the process runs (liveness) |
| `/readyz` | `200 ok` after the first successful collection, `503` before (readiness) |
| `/debug/pprof/` | Go profiling, only with `--enable-pprof` |

## Helm values

```bash
helm show values tcplens/tcplens
```

### Agent

`agent.*` values map to the flags above.

| Value | Default | Flag |
| --- | --- | --- |
| `agent.collectInterval` | `5s` | `--collect-interval` |
| `agent.maxFlows` | `65536` | `--max-flows` |
| `agent.maxPeers` | `50` | `--max-peers` |
| `agent.idleTimeout` | `15m` | `--idle-timeout` |
| `agent.rttSampleRate` | `8` | `--rtt-sample-rate` |
| `agent.attachMode` | `auto` | `--attach-mode` |
| `agent.dns` | `false` | `--dns` |
| `agent.kernelBTFHostPath` | `""` | node directory mounted read-only and passed as `--kernel-btf` |
| `agent.logLevel` | `info` | `--log-level` |
| `agent.enablePprof` | `false` | `--enable-pprof` |
| `agent.port` | `9890` | port of `--listen-address`, the probes and the Service |
| `agent.extraArgs` | `[]` | any other flags, for example `["--metrics-path=/m"]` |
| `agent.extraEnv` | `[]` | extra environment variables, in the usual `name`/`value` form |

The chart always runs the agent with `--kubernetes=true` and `--cgroup-root=/host/sys/fs/cgroup`,
and sets `NODE_NAME` from the pod's node (exported over OTLP as `k8s.node.name`).

### XDP filter

| Value | Default | Effect |
| --- | --- | --- |
| `xdp.interfaces` | `[]` | `--xdp-interfaces`; non-empty enables the filter, hostNetwork and `NET_ADMIN` |
| `xdp.dryRun` | `true` | `--xdp-dry-run` |
| `xdp.rateLimit` | `0` | `--xdp-rate-limit` |
| `xdp.rules` | `[]` | rules rendered into a ConfigMap mounted as `--xdp-rules` |
| `xdp.existingConfigMap` | `""` | your own ConfigMap (key `rules`) instead of `xdp.rules` |

### OTLP

| Value | Default | Flag |
| --- | --- | --- |
| `otlp.endpoint` | `""` | `--otlp-endpoint`; empty disables OTLP export |
| `otlp.protocol` | `http/protobuf` | `--otlp-protocol` |
| `otlp.insecure` | `false` | `--otlp-insecure` |
| `otlp.interval` | `30s` | `--otlp-interval` |
| `otlp.headersSecret.name`, `.key` | `""` | `--otlp-headers`, read from a Secret key (`TCPLENS_OTLP_HEADERS`) |

### Image

| Value | Default | Description |
| --- | --- | --- |
| `image.repository` | `ghcr.io/mehdi124/tcplens` | Image repository |
| `image.tag` | `v` + chart `appVersion` | Image tag |
| `image.pullPolicy` | `IfNotPresent` | Pull policy |
| `imagePullSecrets` | `[]` | Secrets for a private registry or mirror |

### Scheduling and resources

| Value | Default | Description |
| --- | --- | --- |
| `resources` | requests 50m CPU and 64Mi, limit 256Mi | Container resources. Memory grows with active flows and series; 64Mi is plenty for a typical node |
| `priorityClassName` | `""` | Set `system-node-critical` to keep agents scheduled under pressure |
| `nodeSelector` | `kubernetes.io/os: linux` | Nodes to run on |
| `tolerations` | `[{operator: Exists}]` | Tolerate every taint, so every node is measured |
| `affinity` | `{}` | Affinity rules |
| `updateStrategy` | `RollingUpdate`, `maxUnavailable: 1` | DaemonSet update strategy |
| `podAnnotations`, `podLabels` | `{}` | Extra pod metadata |

### Security

| Value | Default | Description |
| --- | --- | --- |
| `securityContext` | not privileged; drop all, add `BPF`, `PERFMON`, `SYS_RESOURCE`; read-only root; RuntimeDefault seccomp | Container security context. See [Security](./security.md) before changing it |
| `podSecurityContext` | `{}` | Pod security context |
| `hostCgroupPath` | `/sys/fs/cgroup` | Host path of the cgroup v2 file system, mounted read-only |
| `serviceAccount.create` | `true` | Create a service account |
| `serviceAccount.name` | generated | Name of the service account |
| `serviceAccount.annotations` | `{}` | Service account annotations |
| `rbac.create` | `true` | Create the ClusterRole and ClusterRoleBinding (`get`, `list`, `watch` on pods, Services, nodes) |

### Prometheus and Grafana

| Value | Default | Description |
| --- | --- | --- |
| `prometheusScrapeAnnotations` | `true` | Add `prometheus.io/scrape`, `port` and `path` annotations to the pods |
| `service.enabled` | `true` | Create a headless Service; the ServiceMonitor needs it |
| `service.annotations` | `{}` | Service annotations |
| `serviceMonitor.enabled` | `false` | Create a ServiceMonitor for the Prometheus Operator |
| `serviceMonitor.interval` | `30s` | Scrape interval; a multiple of `agent.collectInterval` |
| `serviceMonitor.scrapeTimeout` | `10s` | Scrape timeout |
| `serviceMonitor.labels` | `{}` | Labels your Prometheus selects, for example `release: kube-prometheus-stack` |
| `serviceMonitor.relabelings` | `[]` | Relabelings before the scrape |
| `serviceMonitor.metricRelabelings` | `[]` | Relabelings of scraped samples |
| `prometheusRule.enabled` | `false` | Create a PrometheusRule with [alerts](./alerts.md) |
| `prometheusRule.labels` | `{}` | Labels your Prometheus selects rules by |
| `prometheusRule.thresholds.*` | see [alerts](./alerts.md#tuning) | Alert thresholds |
| `prometheusRule.disabled` | `[]` | Names of alerts to leave out |
| `prometheusRule.extraGroups` | `[]` | More rule groups in the same PrometheusRule |
| `grafanaDashboard.enabled` | `false` | Create a ConfigMap with the [dashboard](./grafana.md) |
| `grafanaDashboard.namespace` | release namespace | Namespace of the ConfigMap, if your sidecar only watches its own |
| `grafanaDashboard.labels` | `grafana_dashboard: "1"` | Labels the Grafana sidecar selects |
| `grafanaDashboard.annotations` | `{}` | For example `grafana_folder: Networking` |

The chart validates values against [`values.schema.json`](../deploy/helm/tcplens/values.schema.json):
a misspelled key or a wrong type fails `helm install` instead of being ignored.

## Examples

A large cluster with kube-prometheus-stack, where gateways talk to many peers:

```yaml
# values.yaml
agent:
  maxPeers: 200
  idleTimeout: 10m
priorityClassName: system-node-critical
serviceMonitor:
  enabled: true
  labels:
    release: kube-prometheus-stack
grafanaDashboard:
  enabled: true
  annotations:
    grafana_folder: Networking
```

Drop a metric you do not use, at scrape time:

```yaml
serviceMonitor:
  enabled: true
  metricRelabelings:
    - sourceLabels: [__name__]
      regex: tcplens_tcp_rtt_seconds_bucket
      action: drop
```

Or disable RTT sampling in the kernel altogether with `agent.rttSampleRate: 0`.
