# Getting started

This page runs tcplens in **standalone mode**: a single binary on one Linux host, exporting
Prometheus metrics labeled by IP address. In a Kubernetes pod the agent labels flows by pod and
workload instead (see [Kubernetes labels](./features/kubernetes-labels.md)); to install it on a
cluster, see [Installation](./installation.md).

## Requirements

- Linux 5.8 or newer, x86-64 or arm64
- Kernel BTF at `/sys/kernel/btf/vmlinux` (built with `CONFIG_DEBUG_INFO_BTF=y`). Ubuntu
  22.04+, Debian 12+, RHEL 9, Fedora, Amazon Linux 2023 and the EKS, GKE and AKS node images
  all have it.
- Root, or the capabilities `CAP_BPF`, `CAP_PERFMON` and `CAP_SYS_RESOURCE`

Check BTF:

```bash
ls -l /sys/kernel/btf/vmlinux
```

## Build

Prebuilt binaries are on the [releases page](https://github.com/mehdi124/tcplens/releases)
([how to install](./installation.md#single-host)). To build from source you need Go 1.26+:

```bash
git clone https://github.com/mehdi124/tcplens.git
cd tcplens
make build
```

The eBPF object is generated and committed, so building the agent does not need clang. To
change the C code, run `make generate` (needs clang and llvm).

## Run

```bash
sudo ./bin/tcplens-agent
```

```json
{"level":"INFO","msg":"starting tcplens-agent","version":"dev","kernel":"6.8.0-45-generic"}
{"level":"INFO","msg":"labeling flows","mode":"standalone","max_peers":50,"idle_timeout":"15m0s"}
{"level":"INFO","msg":"attached eBPF program","program":"handle_retransmit","hook":"tcp:tcp_retransmit_skb","attach_type":"tp_btf"}
{"level":"INFO","msg":"attached eBPF program","program":"handle_set_state","hook":"sock:inet_sock_set_state","attach_type":"tp_btf"}
{"level":"INFO","msg":"attached eBPF program","program":"handle_tcp_probe","hook":"tcp:tcp_probe","attach_type":"tp_btf"}
{"level":"INFO","msg":"attached eBPF program","program":"handle_send_reset","hook":"tcp:tcp_send_reset","attach_type":"tp_btf"}
{"level":"INFO","msg":"attached eBPF program","program":"handle_receive_reset","hook":"tcp:tcp_receive_reset","attach_type":"tp_btf"}
{"level":"INFO","msg":"serving metrics","address":":9890","path":"/metrics","collect_interval":"5s"}
```

Check the endpoints:

```bash
curl -s localhost:9890/readyz   # ok once the first collection succeeded
curl -s localhost:9890/metrics | grep ^tcplens_
```

## See it work

Add 10% packet loss on the loopback interface, send some traffic and watch the counter grow.
This needs `iproute2` and `iperf3`:

```bash
sudo tc qdisc add dev lo root netem loss 10%
iperf3 -s -D -p 5201
iperf3 -c 127.0.0.1 -p 5201 -t 5
sudo tc qdisc del dev lo root

curl -s localhost:9890/metrics | grep ^tcplens_tcp_retransmits_total
```

```
tcplens_tcp_retransmits_total{local_addr="127.0.0.1",port="5201",remote_addr="127.0.0.1",role="client",state="ESTABLISHED"} 16
tcplens_tcp_retransmits_total{local_addr="127.0.0.1",port="5201",remote_addr="127.0.0.1",role="server",state="ESTABLISHED"} 3
```

The same traffic also fills the other metrics:

```bash
curl -s localhost:9890/metrics | grep -E '^tcplens_tcp_(rtt_seconds_count|connections_opened_total|connect_duration_seconds_count)'
```

See the [feature pages](./features/) for what each metric and label means, with example queries.

## Scrape with Prometheus

```yaml
scrape_configs:
  - job_name: tcplens
    static_configs:
      - targets: ["my-host:9890"]
```

## Configuration

Every flag can also be set with an environment variable: `--max-flows` becomes
`TCPLENS_MAX_FLOWS`. For example, to read the maps every second and label at most 20 peers per
address:

```bash
sudo ./bin/tcplens-agent --collect-interval 1s --max-peers 20
```

[Configuration](./configuration.md) lists every flag and the HTTP endpoints.

## Overhead

On a test host with 20% packet loss and constant traffic the agent used about 15 MB of resident
memory. The kernel side only does work when a segment is retransmitted, so a healthy host pays
almost nothing.

## Troubleshooting

| Error | Fix |
| --- | --- |
| `kernel BTF not found at /sys/kernel/btf/vmlinux` | Use a kernel built with `CONFIG_DEBUG_INFO_BTF=y` |
| `operation not permitted` | Run as root or grant `CAP_BPF`, `CAP_PERFMON` and `CAP_SYS_RESOURCE` |
| `listen on :9890: address already in use` | Pick another port with `--listen-address` |
| `kernel does not support BPF tracing programs` | tcplens needs Linux 5.8+ with BTF |
| `eBPF feature disabled: it could not be loaded on this kernel` (warning) | The other features keep working. The log line has the reason; please open an issue with it and `uname -r` |
| `fentry needs BPF trampolines` | Only with `--attach-mode fentry`: the kernel has no fentry support. Use `auto` |
| `connect to Kubernetes (use --kubernetes=false outside a cluster)` | The agent found `KUBERNETES_SERVICE_HOST` or `--kubeconfig` but cannot reach the API server. Fix the kubeconfig, or run with `--kubernetes=false` |
| `pods on the host network cannot be identified` (warning) | No cgroup v2 at `--cgroup-root`; pods are found by IP address only. Mount the host's `/sys/fs/cgroup` or set `--cgroup-root` |
| `load eBPF programs: ... verifier` | Please [open an issue](https://github.com/mehdi124/tcplens/issues) with the full error and `uname -r` |
