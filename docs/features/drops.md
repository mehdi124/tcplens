# TCP drops

`tcplens_tcp_drops_total` counts TCP packets the kernel dropped, per flow and **drop reason**.
Retransmits tell you that packets were lost; drops on this host tell you where and why:
a full socket backlog, a checksum error, a firewall rule, a SYN to a port nobody listens on.

Needs Linux 5.17 or newer. On older kernels this feature is disabled with a warning and the
others keep working.

## Metric

```
tcplens_tcp_drops_total{local_addr="10.0.0.1",remote_addr="10.0.0.7",reason="netfilter_drop"} 31
```

| Label | Meaning |
| --- | --- |
| `local_addr`, `remote_addr` | The two ends of the flow (in Kubernetes mode: [pod and workload labels](./kubernetes-labels.md)) |
| `reason` | Why the kernel dropped the packet (below) |

There is no `port` or `role` label. Many drops have no socket (a SYN to a closed port, a scan),
so ports would be unbounded; dropping them keeps one series per peer and reason.

## Reasons

The reason is the kernel's `enum skb_drop_reason`, lowercased without the `SKB_DROP_REASON_`
prefix. The kernel numbers them differently from version to version, so the agent reads the
names from the running kernel's BTF; a reason it cannot name is reported as `reason_<number>`.
Common ones for TCP:

| Reason | Usually means |
| --- | --- |
| `no_socket` | A segment for a port or connection that does not exist: a closed port, a connection the host already forgot, a port scan |
| `netfilter_drop` | An iptables or nftables rule dropped it: a NetworkPolicy, a firewall |
| `tcp_csum` | Bad checksum: broken NIC offload or corruption on the path |
| `socket_backlog`, `proto_mem` | The receiver cannot keep up or TCP memory is exhausted |
| `tcp_listen_overflow` | A listener's accept queue is full: the application is not accepting fast enough |
| `tcp_zerowindow`, `tcp_ofomerge`, `tcp_old_data`, `tcp_invalid_sequence` | Segments outside the receive window or already received, often after retransmits |
| `not_specified` | The kernel dropped it without giving a reason |

The full list is in [`include/net/dropreason-core.h`](https://github.com/torvalds/linux/blob/master/include/net/dropreason-core.h)
of the kernel source; newer kernels have more, more precise reasons.

## Example queries

Drops per second by reason:

```promql
sum by (reason) (rate(tcplens_tcp_drops_total[5m]))
```

Workloads whose traffic is dropped by a firewall or NetworkPolicy:

```promql
sum by (local_workload, remote_workload) (rate(tcplens_tcp_drops_total{reason="netfilter_drop"}[5m])) > 0
```

Listeners overflowing (needs a recent kernel):

```promql
sum by (local_workload) (rate(tcplens_tcp_drops_total{reason="tcp_listen_overflow"}[5m])) > 0
```

## How it works

| | |
| --- | --- |
| Kernel hook | `skb:kfree_skb` tracepoint (`tp_btf`), which carries the drop reason since Linux 5.17. No fentry fallback: the function behind it was renamed in Linux 6.11 |
| Program | [`bpf/drop.bpf.c`](../../bpf/drop.bpf.c) |
| Map | `drops`: per-CPU LRU hash, key = flow (addresses, family, reason, cgroup id) with ports zeroed, value = counter |

**Which flow a drop belongs to.** If the packet belongs to a connected TCP socket (drops on the
send path, or after socket lookup on the receive path), the flow is the socket's, exactly as in
the other features, with its cgroup. Otherwise the program reads the packet's IP header and
treats it as received: the local address is its destination, the remote its source. Only the
IP header is read, never the payload.

`skb:kfree_skb` fires for drops of every protocol; the program returns right away for anything
that is not TCP over IPv4 or IPv6, so its cost scales with the drop rate, not with traffic.

## Limits

- **Direction without a socket.** Packets without a socket are taken as received. Packets that
  were being sent or forwarded without a socket (for example pod traffic routed through the
  node and dropped there) are reported with their destination as the local side.
- **IPv6 extension headers.** IPv6 packets with extension headers before the TCP header are not
  counted.
- **Pod attribution.** Without a socket there is no cgroup, so the local pod is found by its IP
  address; drops addressed to the node itself belong to `host`.
- **Drops outside the kernel's view** (on the network, in a NIC, in another host) are not seen:
  they show up as [retransmits](./retransmits.md).
