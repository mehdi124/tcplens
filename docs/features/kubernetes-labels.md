# Kubernetes labels

On Kubernetes, tcplens labels every flow metric with **who** is talking instead of IP addresses:
the local side by namespace, pod and workload, the remote side by namespace, workload and kind.
Pod IPs change on every restart; workload names do not, so dashboards and alerts keep working
across rollouts.

```
tcplens_tcp_retransmits_total{local_namespace="shop",local_pod="checkout-7d9f8b6c5-x2x4z",local_workload="checkout",remote_namespace="shop",remote_workload="payments",remote_kind="service",port="8080",role="client",state="ESTABLISHED"} 42
```

## Labels

| Label | Meaning |
| --- | --- |
| `local_namespace` | Namespace of the local pod; empty for processes outside pods |
| `local_pod` | Name of the local pod; empty for processes outside pods |
| `local_workload` | Workload of the local pod (see below), or `host` for processes outside pods, such as the kubelet |
| `remote_namespace` | Namespace of the peer; empty for nodes and external addresses |
| `remote_workload` | Name of the peer: a workload, a Service, a node, `localhost`, an external IP address or `other` |
| `remote_kind` | What the peer is, see below |

The other labels (`port`, `role`, `state`, `result`, `direction`) are the same as in standalone
mode and are described on each [feature page](./README.md). `local_addr` and `remote_addr` are
not exported in Kubernetes mode.

Peers are labeled by workload, never by pod: a Deployment with 100 replicas is one peer, not 100.
The local side does include the pod, because the pods on one node are few and it answers "which
replica is having trouble?".

### `remote_kind`

| Value | The peer address is | `remote_workload` is |
| --- | --- | --- |
| `deployment`, `statefulset`, `daemonset`, `replicaset`, `job`, `cronjob` | the IP of a pod owned by that kind of controller | the controller's name |
| `static` | the IP of a static pod (for example `kube-apiserver`) | the manifest name, without the node suffix |
| `pod` | the IP of a pod without a controller | the pod name |
| any other kind, lowercased (for example `rollout`) | the IP of a pod owned by a custom controller | the controller's name |
| `service` | a Service cluster IP | the Service name |
| `node` | an address of a node (so also any pod on the host network), or the first address of the node's pod CIDR, which bridge-based CNIs give to the node and kubelet health probes come from | the node name |
| `loopback` | `127.0.0.0/8` or `::1` | `localhost` |
| `external` | anything else | the IP address |
| `other` | any peer beyond the [peer limit](./cardinality.md) | `other` |

**Services.** Whether a connection to a Service shows up as `service` or as the backend pod's
workload depends on the Service proxy. With kube-proxy (iptables or IPVS) the socket keeps the
cluster IP as its peer, so the client sees `remote_kind="service"`, and the server sees the
client pod's workload. With proxies that rewrite the address in `connect()` (for example Cilium's
socket load balancer) the client sees the backend pod's workload directly.

## How workloads are found

A pod's workload comes from its controller owner reference:

- **Deployment.** A pod owned by the ReplicaSet `<name>-<hash>`, whose `pod-template-hash` label
  is `<hash>`, belongs to the Deployment `<name>`. The Deployment controller names ReplicaSets
  exactly this way, so no ReplicaSet has to be watched.
- **CronJob.** A pod owned by the Job `<name>-<digits>` (8 or more digits: the scheduled time in
  minutes) belongs to the CronJob `<name>`. Other Jobs are reported as `job`.
- **Static pods** are owned by their node; the `-<node>` suffix of their name is removed.
- **StatefulSet, DaemonSet and other controllers** are the owner itself.
- **Pods without an owner** are their own workload.

## How sockets are matched to pods

**Local side.** Every socket records the cgroup v2 id of the process that created it (accepted
sockets inherit the cgroup of the listening socket). The kubelet puts each pod in a cgroup whose
path contains the pod UID, for example

```
/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod<uid>.slice/cri-containerd-<id>.scope
```

Static pods have no API UID; the kubelet names their cgroup after the hash of the manifest
(32 hex digits), which the mirror pod carries in its `kubernetes.io/config.mirror` annotation.

The agent walks the host's cgroup file system (`--cgroup-root`), maps cgroup ids to pod UIDs, and
walks it again when it meets a cgroup id it has not seen (at most every 5 seconds). This finds
pods on the host network too. If the cgroup is not a pod's, the local IP address is looked up
among pod IPs; if that fails too, the socket belongs to `host`.

**Remote side.** The peer address is looked up among pod IPs (pods on the host network excluded,
since they share the node's address), then Service cluster IPs, then node addresses. A peer on
the host network is therefore always reported as its node: an address cannot tell which
host-network process answered.

The agent watches pods, Services and nodes cluster-wide with informers that keep only names,
owner references and addresses. It needs `get`, `list` and `watch` on `pods`, `services` and
`nodes`, and nothing else. It waits until these caches are filled before the first collection.
Nothing is lost while it waits: kernel values are cumulative, so the first collection includes
everything since the programs were attached.

## Configuration

| Flag | Default | Description |
| --- | --- | --- |
| `--kubernetes` | `auto` | `auto` uses Kubernetes labels when the agent runs in a pod (`KUBERNETES_SERVICE_HOST` is set) or `--kubeconfig` is given; `true` always, `false` never |
| `--kubeconfig` | | kubeconfig file; empty uses the pod's service account |
| `--cgroup-root` | `/sys/fs/cgroup` | Where the host's cgroup v2 file system is mounted in the agent's container |

The agent logs the mode it uses:

```json
{"level":"INFO","msg":"labeling flows","mode":"kubernetes","max_peers":50,"idle_timeout":"15m0s"}
```

## Example

Two Deployments in a kind cluster, `client` calling the Service of `server` every 200 ms:

```
tcplens_tcp_connections_opened_total{local_namespace="shop",local_pod="client-75dc6dbf6d-rbmd5",local_workload="client",port="80",remote_kind="service",remote_namespace="shop",remote_workload="server",role="client"} 75
tcplens_tcp_connections_opened_total{local_namespace="shop",local_pod="server-56d8549b4d-lg92c",local_workload="server",port="80",remote_kind="deployment",remote_namespace="shop",remote_workload="client",role="server"} 38
tcplens_tcp_connections_opened_total{local_namespace="kube-system",local_pod="kube-apiserver-tcplens-control-plane",local_workload="kube-apiserver",port="2379",remote_kind="loopback",remote_namespace="",remote_workload="localhost",role="client"} 12
tcplens_tcp_connections_opened_total{local_namespace="",local_pod="",local_workload="host",port="8080",remote_kind="deployment",remote_namespace="kube-system",remote_workload="coredns",role="client"} 4
```

The client sees the Service (kube-proxy keeps the cluster IP as the socket's peer), each server
replica sees the client's Deployment, `kube-apiserver` runs on the host network and is still
found by its cgroup, and the kubelet's probes of CoreDNS come from `host`.

## Example queries

Retransmit rate between workloads:

```promql
sum by (local_namespace, local_workload, remote_namespace, remote_workload) (
  rate(tcplens_tcp_retransmits_total[5m])
)
```

p99 connect latency from each workload to each Service:

```promql
histogram_quantile(0.99,
  sum by (local_workload, remote_workload, le) (
    rate(tcplens_tcp_connect_duration_seconds_bucket{remote_kind="service"}[5m])
  )
)
```

The replicas of a workload with the highest RTT to their peers:

```promql
topk(5,
  sum by (local_pod) (rate(tcplens_tcp_rtt_seconds_sum{local_workload="checkout"}[5m]))
  / sum by (local_pod) (rate(tcplens_tcp_rtt_seconds_count{local_workload="checkout"}[5m]))
)
```

Traffic leaving the cluster, by destination:

```promql
topk(10, sum by (remote_workload) (rate(tcplens_tcp_connections_opened_total{remote_kind="external"}[5m])))
```

## Limits

- **cgroup v1.** Without cgroup v2 the agent logs a warning and finds local pods by IP only;
  pods on the host network are then reported as `host`.
- **Address reuse.** A pod IP can be reused by a new pod right after the old one is deleted.
  Flows read in that window may be attributed to either pod.
- **Short-lived pods** that end before the next collection (5 seconds by default) are no longer in
  the cache; their flows are reported as `host` on the local side or by IP address on the
  remote side.
- **Service IPs** other than cluster IPs (external IPs, load balancer IPs, node ports) are not
  resolved to the Service.
