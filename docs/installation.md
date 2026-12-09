# Installation

tcplens runs as one agent per node. On Kubernetes it is a DaemonSet installed with the Helm chart
or plain manifests; on a single Linux host it is one static binary.

> [!NOTE]
> The container image, binaries and chart are published from v0.1.0. Before that tag exists,
> build from source as described in [Getting started](./getting-started.md#build).

## Requirements

| | Minimum | Notes |
| --- | --- | --- |
| Kernel | Linux 5.8, x86-64 or arm64 | 5.8 added `CAP_BPF` and BTF-typed tracepoints |
| BTF | `/sys/kernel/btf/vmlinux` | Kernel built with `CONFIG_DEBUG_INFO_BTF=y` |
| cgroup | v2 | Needed to find the pod of each socket; with v1, pods are found by IP only |
| Kubernetes | 1.27 | Any CNI and any Service proxy |
| Prometheus | any | Scrapes `/metrics` on port 9890 |

Ubuntu 22.04+, Debian 12+, RHEL 9, Fedora, Amazon Linux 2023, Bottlerocket, Talos and the default
node images of EKS, GKE and AKS meet all of these. Check a node:

```bash
uname -r
ls -l /sys/kernel/btf/vmlinux
stat -fc %T /sys/fs/cgroup   # cgroup2fs means cgroup v2
```

## Helm (recommended)

```bash
helm repo add tcplens https://mehdi124.github.io/tcplens
helm repo update
helm install tcplens tcplens/tcplens -n tcplens --create-namespace
```

The chart is also published as an OCI artifact:

```bash
helm install tcplens oci://ghcr.io/mehdi124/charts/tcplens -n tcplens --create-namespace
```

Check that an agent runs on every node and is ready:

```bash
kubectl -n tcplens get daemonset tcplens
kubectl -n tcplens logs daemonset/tcplens | head
```

```json
{"level":"INFO","msg":"starting tcplens-agent","version":"v0.1.0","kernel":"6.8.0-1015-aws"}
{"level":"INFO","msg":"labeling flows","mode":"kubernetes","max_peers":50,"idle_timeout":"15m0s"}
{"level":"INFO","msg":"serving metrics","address":":9890","path":"/metrics","collect_interval":"5s"}
```

See the metrics of one agent:

```bash
kubectl -n tcplens port-forward daemonset/tcplens 9890 &
curl -s localhost:9890/metrics | grep ^tcplens_tcp_connections_opened_total | head
```

Every value of the chart is listed in [Configuration](./configuration.md#helm-values).

### Pod Security admission

The agent needs kernel capabilities and a read-only `hostPath` mount of `/sys/fs/cgroup`, which
the `baseline` and `restricted` [Pod Security Standards](https://kubernetes.io/docs/concepts/security/pod-security-standards/)
reject. If your cluster enforces one of them by default, allow the namespace:

```bash
kubectl label namespace tcplens pod-security.kubernetes.io/enforce=privileged
```

The pod is still not privileged; [Security](./security.md) lists exactly what it can do.

## Prometheus

**Prometheus Operator** (for example kube-prometheus-stack): create a ServiceMonitor, with the
label your Prometheus selects:

```bash
helm upgrade --install tcplens tcplens/tcplens -n tcplens --create-namespace \
  --set serviceMonitor.enabled=true \
  --set serviceMonitor.labels.release=kube-prometheus-stack
```

The ServiceMonitor adds a `node` label with the name of each agent's node. Add
`--set prometheusRule.enabled=true` for ready-made [alerts](./alerts.md).

**Annotation-based discovery** (the community Prometheus chart and many hand-written configs):
the pods carry `prometheus.io/scrape: "true"`, `prometheus.io/port` and `prometheus.io/path`
annotations by default, so nothing else is needed. Turn them off with
`--set prometheusScrapeAnnotations=false`.

**Other setups**: scrape port `9890` of every pod with the label
`app.kubernetes.io/name=tcplens`.

### OpenTelemetry

To push the metrics to an OpenTelemetry collector instead of (or besides) scraping, set
`otlp.endpoint`; see [OTLP export](./features/otlp.md).

## kubectl plugin

For a live view in the terminal without Prometheus, install the
[`kubectl tcplens top`](./features/top.md) plugin from the release archives.

## Grafana

```bash
helm upgrade --install tcplens tcplens/tcplens -n tcplens --reuse-values \
  --set grafanaDashboard.enabled=true
```

This creates a ConfigMap labeled `grafana_dashboard: "1"`, which the Grafana sidecar of
kube-prometheus-stack and of the Grafana chart loads. Without the sidecar, import
[`deploy/grafana/tcplens.json`](../deploy/grafana/tcplens.json) by hand. See
[Grafana dashboard](./grafana.md).

## Plain manifests

[`deploy/manifests/tcplens.yaml`](../deploy/manifests/tcplens.yaml) is the chart rendered with
default values into the `tcplens` namespace:

```bash
kubectl apply -f https://raw.githubusercontent.com/mehdi124/tcplens/main/deploy/manifests/tcplens.yaml
```

For any other change, use the chart or render your own:

```bash
helm template tcplens tcplens/tcplens -n tcplens -f my-values.yaml > tcplens.yaml
```

## Single host

Download the archive for your architecture from the
[releases page](https://github.com/mehdi124/tcplens/releases), check it and run it as root:

```bash
VERSION=0.1.0 ARCH=amd64   # or arm64
curl -sSLO https://github.com/mehdi124/tcplens/releases/download/v${VERSION}/tcplens_${VERSION}_linux_${ARCH}.tar.gz
curl -sSLO https://github.com/mehdi124/tcplens/releases/download/v${VERSION}/checksums.txt
sha256sum --ignore-missing -c checksums.txt
tar xzf tcplens_${VERSION}_linux_${ARCH}.tar.gz tcplens-agent
sudo ./tcplens-agent
```

Outside Kubernetes the agent labels flows by IP address ([standalone mode](./getting-started.md)).
To run it as a service:

```ini
# /etc/systemd/system/tcplens.service
[Unit]
Description=tcplens TCP metrics agent
After=network-online.target

[Service]
ExecStart=/usr/local/bin/tcplens-agent
# Root, but limited to the three capabilities the agent needs.
CapabilityBoundingSet=CAP_BPF CAP_PERFMON CAP_SYS_RESOURCE
ProtectSystem=strict
ProtectHome=yes
NoNewPrivileges=yes
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

```bash
sudo install -m 0755 tcplens-agent /usr/local/bin/
sudo systemctl daemon-reload
sudo systemctl enable --now tcplens
```

Or with Docker:

```bash
docker run -d --name tcplens --network host \
  --cap-drop ALL --cap-add BPF --cap-add PERFMON --cap-add SYS_RESOURCE \
  ghcr.io/mehdi124/tcplens:v0.1.0 --kubernetes=false
```

## Verify the release

Images and checksums are signed with [cosign](https://github.com/sigstore/cosign) keyless
signatures from the release workflow. See [Security](./security.md#verifying-releases).

## Upgrade

```bash
helm repo update
helm upgrade tcplens tcplens/tcplens -n tcplens --reuse-values
```

The DaemonSet replaces one agent at a time. While an agent restarts its node is not measured,
and its counters start again from zero, which `rate()` handles like any counter reset.

## Uninstall

```bash
helm uninstall tcplens -n tcplens
kubectl delete namespace tcplens
```

The eBPF programs are detached when the agent exits; nothing stays in the kernel.
