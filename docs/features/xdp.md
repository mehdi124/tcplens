# XDP packet filter

An optional filter for the nodes' network interfaces: drop packets from blocked source
addresses, and limit how many packets per second one source address may send. It runs as an
XDP program, before the kernel allocates anything for a packet, which makes it cheap enough to
shed a flood that would otherwise overwhelm the node.

Unlike the rest of tcplens, **this feature drops packets**. It is off unless you name
interfaces, and the chart starts it in dry-run mode, which only counts what it would drop.

## How a packet is judged

For every IPv4 and IPv6 packet received on a filtered interface (one VLAN tag allowed):

1. The **longest matching prefix** among the rules decides, as in a routing table:
   - `block` drops the packet;
   - `allow` passes it and exempts it from rate limiting.
2. Otherwise, with `--xdp-rate-limit N`, packets from each source address are counted in
   1-second windows; packets beyond N in a window are dropped.
3. Everything else passes, including ARP and other non-IP traffic.

Only the Ethernet, VLAN and IP headers are read. Packets the node sends are not filtered.

## Rules file

```text
# block a network, except one host in it
block 203.0.113.0/24
allow 203.0.113.10
# a bare address or prefix means block
198.51.100.7
# never rate limit the cluster's own networks
allow 10.0.0.0/8
block 2001:db8::/32
```

The agent checks the file every 10 seconds and applies changes without dropping a packet it
should pass. A file that cannot be parsed is reported in the log and the previous rules stay.
At most 65536 rules per address family.

## Run it

Single host:

```bash
sudo ./bin/tcplens-agent --xdp-interfaces eth0 --xdp-rules /etc/tcplens/xdp-rules \
  --xdp-rate-limit 20000 --xdp-dry-run
```

Helm:

```yaml
xdp:
  interfaces: [eth0]
  rateLimit: 20000
  rules:
    - allow 10.0.0.0/8      # pod and node networks: never limited
    - block 203.0.113.0/24
  dryRun: true              # watch tcplens_xdp_packets_total first, then set false
```

Enabling it changes how the agent runs (see [security](../security.md#xdp-filter)):

- **hostNetwork**: the agent runs in the node's network namespace to reach its interfaces.
  Its metrics port (9890) is then a port on the node.
- **`CAP_NET_ADMIN`**: needed to attach XDP programs.

Name the interfaces that receive outside traffic (`eth0`, `ens5`, `bond0`). Do not filter the
pod interfaces of your CNI. The rules use the source address as the packet carries it on that
interface: behind a load balancer that does not preserve client addresses, every client looks
like the load balancer, so exempt it with `allow`.

When the agent stops, the filter is detached and every packet passes again.

## Metrics

| Metric | Labels | Meaning |
| --- | --- | --- |
| `tcplens_xdp_packets_total` | `interface`, `verdict` | Packets seen: `passed`, `blocked`, `rate_limited` |
| `tcplens_xdp_rules` | — | Rules loaded |
| `tcplens_xdp_dry_run` | — | 1 in dry-run mode |

What would be dropped, per second:

```promql
sum by (instance, verdict) (rate(tcplens_xdp_packets_total{verdict!="passed"}[5m]))
```

## Requirements and limits

- Linux 5.9 or newer (XDP links). Drivers without native XDP use generic XDP, which works
  everywhere but runs later in the receive path and saves less.
- The rate limit is per source address and approximate: the window counter is shared by all
  CPUs without a lock, so a source spread over many CPUs can get a few packets more than the
  limit, and up to 65536 sources are tracked (the least recent are forgotten).
- Sources are addresses, not users: many clients behind one NAT share one limit.
- Not a firewall replacement: no ports, protocols or connection state. Use NetworkPolicies or
  the node's firewall for those.

## Dashboard and alerts

The [dashboard](../grafana.md#xdp-filter) has an XDP filter row, and the chart's
[alerts](../alerts.md#tcplensxdpdropping) include TcplensXDPDropping, which fires while the
filter is enforcing and dropping.
