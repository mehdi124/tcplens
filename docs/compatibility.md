# Compatibility

## Kernels

tcplens needs **Linux 5.8 or newer with BTF** (`/sys/kernel/btf/vmlinux`), on x86-64 or arm64.
Kernels 5.4 to 5.7, and kernels without BTF, work with a BTF file from BTFHub
([kernels without BTF](./features/btfhub.md)).

| Kernel feature | Since | Used for |
| --- | --- | --- |
| `CAP_BPF`, `CAP_PERFMON` | 5.8 | Running without `CAP_SYS_ADMIN` |
| BTF-typed tracepoints (`tp_btf`) | 5.5 | Every program; fentry, then raw tracepoints are the fallbacks (`--attach-mode`) |
| Raw tracepoints (`raw_tp`), global data | 4.17, 5.2 | Kernels without BTF or before 5.5 |
| `tcp_probe`, `tcp_retransmit_skb`, `tcp_send_reset`, `tcp_receive_reset`, `inet_sock_set_state` tracepoints | 4.15–4.16 | The metrics |
| Drop reason in the `kfree_skb` tracepoint | 5.17 | [TCP drops](./features/drops.md); disabled with a warning on older kernels |
| cgroup v2 socket ids (`sk_cgrp_data`) | 4.5 | Matching sockets to pods; both the 5.15+ and the older layout are handled |
| Memory cgroup accounting of BPF maps | 5.11 | Before 5.11 the agent raises `RLIMIT_MEMLOCK`, which needs `CAP_SYS_RESOURCE` |

The programs use CO-RE: one compiled object runs on every kernel, relocated against the
running kernel's BTF at load time. Nothing is compiled on the node.

### Tested kernels

| Kernel | Where |
| --- | --- |
| 5.4 (raw tracepoints), 5.10, 5.15, 6.1, 6.6, 6.12 (LTS) and the latest stable | Nightly [kernel matrix](../.github/workflows/kernels.yml): every program loaded, attached and exercised |
| Ubuntu runner kernel (6.x) | Every CI run: BPF tests, standalone end-to-end test, Kubernetes end-to-end tests on kind |
| Docker Desktop (6.x, arm64) | Development |

## Linux distributions and node images

Any distribution with a 5.8+ kernel built with `CONFIG_DEBUG_INFO_BTF=y` works. These ship BTF
by default:

| Distribution | BTF since |
| --- | --- |
| Ubuntu | 20.10 (22.04 LTS recommended) |
| Debian | 11 |
| RHEL, Rocky, Alma | 9 (RHEL 8's 4.18 kernel is not supported) |
| Fedora | 31 |
| Amazon Linux | 2023 (Amazon Linux 2 with the 5.10 kernel also has BTF) |
| Bottlerocket, Flatcar, Talos | current releases |

Check a node with `ls /sys/kernel/btf/vmlinux` and `uname -r`. For kernels without BTF, give
the agent a BTF file from BTFHub ([how](./features/btfhub.md)); tcplens does not ship them.

## Kubernetes

| | Supported |
| --- | --- |
| Kubernetes | 1.27 and newer; end-to-end tested on 1.27 and the current release |
| Managed | EKS, GKE, AKS and others, with node images that meet the kernel requirements; check older node pools with the commands above |
| Container runtimes | Any CRI runtime that uses the kubelet's pod cgroups (containerd, CRI-O) |
| cgroup | v2 for full support; v1 finds pods by IP only (host-network pods become `host`) |
| CNI | Any. Pods are matched by cgroup first and by IP second, so overlay, native routing and host-network pods all work |
| Service proxy | Any. With kube-proxy, clients see the Service; with socket-level load balancing (Cilium), clients see the backend workload ([details](./features/kubernetes-labels.md#remote_kind)) |
| Architectures | amd64, arm64, mixed clusters (the image is multi-arch) |

## Prometheus and Grafana

| | Supported |
| --- | --- |
| Prometheus | Any version that scrapes the text format; the ServiceMonitor needs the Prometheus Operator |
| Other scrapers | Anything that reads Prometheus or OpenMetrics text: VictoriaMetrics, Grafana Alloy, the OpenTelemetry Collector's Prometheus receiver |
| Grafana | 10 and newer for the bundled dashboard |

## Not supported

- Windows nodes (the chart's node selector skips them).
- Kernels older than 5.4, and kernels older than 5.8 or without BTF unless given a BTF file.
- gVisor and Kata Containers sandboxes: their TCP stacks are not the host kernel's, so their
  connections are not seen.
- UDP and QUIC: tcplens measures TCP only.
