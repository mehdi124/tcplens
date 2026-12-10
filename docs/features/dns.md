# DNS latency

Slow or failing DNS is behind many "the network is slow" reports: every new connection to a
name waits for it first. With `--dns` (Helm: `agent.dns=true`) tcplens times every DNS query
over UDP from the moment it leaves the client to the moment its response reaches the client,
per client pod, DNS server and response code. It also counts queries that never got an answer.

Off by default: it inspects the headers of every packet (see [cost](#cost)) and reads the first
four bytes of DNS messages ([what is read](#what-is-read)).

## Metrics

| Metric | Type | Labels |
| --- | --- | --- |
| `tcplens_dns_request_duration_seconds` | histogram | flow labels, `rcode` |
| `tcplens_dns_timeouts_total` | counter | flow labels |

The local side is the client: the pod, or `host` for processes on the node. The remote side is
the server the client asked: in Kubernetes usually the `kube-dns` Service
(`remote_kind="service"`), or a node-local cache, or an upstream resolver. There is no `port`
or `role` label; the port is always 53 and the local side is always the client.

`rcode` is the response code: `noerror`, `nxdomain` (the name does not exist), `servfail` (the
server failed to resolve it), `refused`, `formerr`, `notimp`, ... or `rcode_<n>`.

A timeout is a query without a response within 5 seconds, the default timeout of the glibc
resolver. A client that retries the same query (same id and port) is timed from its first
attempt, so retries show up as latency.

## Hooks

| Hook | What it does |
| --- | --- |
| `net:net_dev_queue` (tp_btf, raw_tp) | A UDP packet to port 53 that is a query and was sent by a local socket starts a request |
| `net:netif_receive_skb` (tp_btf, raw_tp) | A UDP packet from port 53 that is a response and matches a pending request by addresses, client port and DNS id ends it |

Requests are matched as the client sees them. With a Service in between, the query leaves the
pod addressed to the Service and the response comes back from the Service address after the
reverse NAT, so the pair matches in the pod's network namespace. Packets forwarded by the host
(no local socket) start nothing, so a query is timed once although it crosses several devices.

## Example queries

p99 DNS latency per client workload:

```promql
histogram_quantile(0.99,
  sum by (local_namespace, local_workload, le) (rate(tcplens_dns_request_duration_seconds_bucket[5m])))
```

Share of failed lookups (anything but `noerror` and `nxdomain`) per client:

```promql
sum by (local_namespace, local_workload) (rate(tcplens_dns_request_duration_seconds_count{rcode!~"noerror|nxdomain"}[5m]))
/
sum by (local_namespace, local_workload) (rate(tcplens_dns_request_duration_seconds_count[5m]))
```

Timeouts per DNS server:

```promql
sum by (remote_namespace, remote_workload) (rate(tcplens_dns_timeouts_total[5m]))
```

A high `nxdomain` rate is often the Kubernetes search path at work (`ndots:5`): a lookup of
`api.example.com` first tries `api.example.com.<namespace>.svc.cluster.local` and the other
search domains. A trailing dot or a lower `ndots` in the pod's `dnsConfig` avoids it.

## What is read

The IP and UDP headers of every packet sent or received, and for UDP packets to or from port
53 the first four bytes of the DNS header: the transaction id and the flags (query or
response, response code). Never the question, the names asked for or the answers. Names are
not labels, so they cannot appear in metrics either.

## Cost

Both hooks run for every packet the host sends and receives, of every protocol, and stop after
reading the IP header unless it is UDP. Measured on 2 CPUs, that adds about 1 µs of kernel time
per TCP connection (about 1% of one core at 10,000 connections/s), and each DNS query and its
answer cost about 1.9 µs ([performance](../performance.md#with-dns-latency---dns)). On hosts
that move millions of packets per second, measure before enabling it.
At most 16384 requests are pending at once; beyond that the oldest are forgotten without being
counted.

## Limits

- DNS over UDP only: DNS over TCP, DNS over TLS or HTTPS, and mDNS are not measured.
- Clients only. A DNS server pod (CoreDNS) shows up as a client for its own upstream queries.
- A response that is dropped before it reaches the client's namespace counts as a timeout.
- IPv6 packets with extension headers before UDP, and fragmented responses, are not measured.
- Requests are matched by addresses, client port and id. Software that sends many queries
  from one port with the same id at once can mix them up.

## Dashboard and alerts

The [dashboard](../grafana.md#dns) has a DNS row, and the chart's [alerts](../alerts.md)
include TcplensDNSErrors and TcplensDNSLatencyHigh.
