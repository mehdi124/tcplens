# Troubleshooting

Start with the agent's log: it names what failed and why.

```bash
kubectl -n tcplens logs daemonset/tcplens          # Kubernetes
journalctl -u tcplens                              # systemd
```

## The agent does not start

| Log or symptom | Cause | Fix |
| --- | --- | --- |
| Pods stay `Pending` or the DaemonSet has 0 pods, events say `violates PodSecurity` | The namespace enforces the `baseline` or `restricted` Pod Security Standard | `kubectl label namespace tcplens pod-security.kubernetes.io/enforce=privileged` ([why](./security.md#capabilities)) |
| `kernel BTF not found at /sys/kernel/btf/vmlinux` | The kernel was built without `CONFIG_DEBUG_INFO_BTF` | Use a node image with BTF, or pass a BTF file with `--kernel-btf` ([kernels without BTF](./features/btfhub.md)) |
| `kernel BTF: no <release>.btf in <dir>` | `--kernel-btf` points at a directory without a file for this kernel | Add the file for `uname -r` |
| `kernel does not support BPF tracing programs` | Linux older than 5.4, or older than 5.5 without `--kernel-btf` | Upgrade the node's kernel, or use a BTF file |
| `operation not permitted` loading programs on a kernel before 5.8 | No `CAP_BPF` before 5.8 | Add `SYS_ADMIN` to the capabilities ([how](./features/btfhub.md#run-with-it)) |
| `operation not permitted` while loading | Missing capabilities, or a security module blocks `bpf()` | Check that `securityContext` was not overridden; on hosts with AppArmor or SELinux policies for containers, see below |
| `fentry needs BPF trampolines` | `--attach-mode fentry` on a kernel without fentry | Use `--attach-mode auto` |
| `load eBPF programs: ... verifier` | The verifier rejected a program on this kernel | Please [open an issue](https://github.com/mehdi124/tcplens/issues) with the full log and `uname -r` |
| `connect to Kubernetes (use --kubernetes=false outside a cluster)` | The agent cannot reach the API server | Check the service account token and network policies on egress to the API server |
| `listen on :9890: address already in use` | Another process uses the port (host-network pods, or a second agent) | Set `agent.port` / `--listen-address` |
| `OOMKilled` | Many active flows or series on a busy node | Raise `resources.limits.memory`, or lower `agent.maxPeers` / `agent.maxFlows` |

**AppArmor and SELinux.** The default container profiles of Docker and containerd allow `bpf()`
with `CAP_BPF`. Custom or strict profiles may not: the log then shows `operation not permitted`
although the capabilities are granted. Allow `bpf` and `perf_event_open` for the agent, or run
it with an unconfined AppArmor profile; the chart keeps its other security settings:

```bash
helm upgrade tcplens tcplens/tcplens -n tcplens --reuse-values \
  --set securityContext.appArmorProfile.type=Unconfined
```

**Warnings that do not stop the agent:**

| Warning | Meaning |
| --- | --- |
| `eBPF feature disabled: it could not be loaded on this kernel` | One feature (for example RTT) failed to load; the others work. The log line has the reason, please report it with `uname -r` |
| `pods on the host network cannot be identified` | No cgroup v2 at `--cgroup-root`. Pods are found by IP, so host-network pods are reported as `host` |

## Metrics are missing or look wrong

**No `tcplens_tcp_*` metrics at all.** They appear after the first TCP event of each kind. A
quiet node may have none yet. `tcplens_agent_build_info` and `tcplens_agent_bpf_program_info`
are always there; if programs are missing from the latter, the log says why.

**`tcplens_tcp_retransmits_total` stays at zero.** That is good news: the network loses
nothing. To see it work, inject loss as in [Getting started](./getting-started.md#see-it-work).

**No RTT metrics.** `--rtt-sample-rate 0` disables them; with a high rate, quiet connections
may have no sample yet.

**Everything is labeled `local_workload="host"`.** The agent cannot map sockets to pods:

- The host's `/sys/fs/cgroup` is not mounted at `--cgroup-root` (the chart mounts it at
  `/host/sys/fs/cgroup`; check `hostCgroupPath` if your nodes mount cgroup elsewhere).
- The node uses cgroup v1: only pods with their own IP are found.
- The pod ended before the next collection; see [limits](./features/kubernetes-labels.md#limits).

**Peers labeled by IP address (`remote_kind="external"`) although they are in the cluster.**
The address is not a pod, Service cluster IP or node address the agent knows: for example a
load balancer IP, a node port, or an address of another cluster. See
[how sockets are matched](./features/kubernetes-labels.md#how-sockets-are-matched-to-pods).

**The client sees the backend pod, not the Service.** Your Service proxy rewrites the address
in `connect()` (for example Cilium's socket load balancer). That is expected; see
[Services](./features/kubernetes-labels.md#remote_kind).

**Many series with `remote_workload="other"`.** A pod talks to more than `--max-peers` peers.
Raise the limit if you need them, see [cardinality](./features/cardinality.md).

**Series disappear and come back.** A series without traffic for `--idle-timeout` is dropped
and starts from zero when traffic returns. `rate()` handles this.

**Counters drop to zero.** The agent restarted (an upgrade, an OOM kill). Prometheus treats it
as a counter reset.

## Prometheus and Grafana

**Prometheus does not scrape the agents.**

- Prometheus Operator: the ServiceMonitor needs the labels your Prometheus selects
  (`serviceMonitor.labels`, often `release: <name>`), and `service.enabled` must stay `true`.
  Check Status → Targets for `serviceMonitor/tcplens/tcplens`.
- Annotation discovery: check that your scrape config uses `prometheus.io/scrape` on pods and
  that `prometheusScrapeAnnotations` is `true`.
- A NetworkPolicy may block port 9890 from Prometheus.

**The dashboard is empty.** Pick the right data source at the top. The dashboard filters by
`local_namespace` and `local_workload`, which only exist in Kubernetes mode; agents in
standalone mode export `local_addr` instead. "Peers over the limit" is empty in normal
operation.

## Still stuck

[Open an issue](https://github.com/mehdi124/tcplens/issues) with:

- the agent's log from start-up
- `uname -r` and the node OS image
- `kubectl version` and your CNI
- the output of `curl -s localhost:9890/metrics | grep tcplens_agent`
