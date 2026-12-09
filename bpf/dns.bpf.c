// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * DNS request latency per flow and response code. Off unless the agent runs with --dns.
 *
 * Hooks, attached as tp_btf (raw_tp on kernels without built-in BTF):
 *   net:net_dev_queue      every packet handed to a device. A UDP query to port 53 sent by a
 *                          local socket (skb->sk set) starts a request.
 *   net:netif_receive_skb  every packet received. A UDP response from port 53 that matches a
 *                          pending request by addresses, client port and transaction id ends it.
 *
 * The match is made from the client's point of view: with a Service in between, the query
 * leaves the pod for the Service address and the response comes back from it, after the
 * reverse NAT. Packets forwarded through the host (no local socket) start nothing, so a query
 * is timed once even though it crosses several devices. The first matching response ends the
 * request: the measured time is from the query leaving the client to the response reaching
 * the client's network namespace.
 *
 * What is read: the IP and UDP headers and the first four bytes of the DNS header, the
 * transaction id and the flags (query/response bit and response code). Never the question,
 * names or answers. DNS over TCP and encrypted DNS are not measured.
 *
 * Requests without a response stay in dns_pending; user space removes those older than the
 * timeout and counts them in dns_timeouts. Every other program costs a header read per packet,
 * which is why the feature is opt-in.
 */
#include "common.h"
#include "hist.h"
#include <bpf/bpf_tracing.h>

#define ETH_P_IP 0x0800
#define ETH_P_IPV6 0x86DD
#define IPPROTO_UDP 17
#define DNS_PORT 53
#define DNS_FLAG_QR 0x8000
#define DNS_RCODE_MASK 0x000f
#define DNS_MAX_PENDING 16384

/* A request as seen from the client. */
struct dns_query {
	__u8 client[16];
	__u8 server[16];
	__u16 client_port;
	__u16 id;
	__u8 family;
	__u8 _pad[3];
};

struct dns_request {
	__u64 start_ns; /* bpf_ktime_get_ns: CLOCK_MONOTONIC */
	struct flow_key flow;
};

struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, DNS_MAX_PENDING);
	__type(key, struct dns_query);
	__type(value, struct dns_request);
} dns_pending SEC(".maps");

/* Latency by flow; the tag is the response code. */
struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, struct hist);
} dns_latency SEC(".maps");

/* Requests without a response, written by user space only. */
struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, __u64);
} dns_timeouts SEC(".maps");

/* Keep the types in BTF so bpf2go generates them. */
const struct dns_query *unused_dns_query __attribute__((unused));
const struct dns_request *unused_dns_request __attribute__((unused));

struct dns_packet {
	__u8 src[16];
	__u8 dst[16];
	__u16 sport;
	__u16 dport;
	__u16 id;
	__u16 flags;
	__u8 family;
};

/* Parse a UDP/DNS packet whose IP header starts at l3. Returns 0 if it is one. */
static __always_inline int parse_dns(unsigned char *l3, __u16 proto, struct dns_packet *p)
{
	__u8 ip[40];
	__u8 udp[12]; /* UDP header and the first four bytes of the DNS header */
	unsigned char *l4;

	if (!l3)
		return -1;
	if (proto == ETH_P_IP) {
		if (bpf_probe_read_kernel(ip, 20, l3))
			return -1;
		if (ip[0] >> 4 != 4 || ip[9] != IPPROTO_UDP)
			return -1;
		if ((ip[6] & 0x1f) || ip[7])
			return -1; /* not the first fragment */
		__builtin_memcpy(p->src, &ip[12], 4);
		__builtin_memcpy(p->dst, &ip[16], 4);
		p->family = AF_INET;
		l4 = l3 + (ip[0] & 0x0f) * 4;
	} else if (proto == ETH_P_IPV6) {
		if (bpf_probe_read_kernel(ip, 40, l3))
			return -1;
		/* Packets with extension headers before UDP are not measured. */
		if (ip[0] >> 4 != 6 || ip[6] != IPPROTO_UDP)
			return -1;
		__builtin_memcpy(p->src, &ip[8], 16);
		__builtin_memcpy(p->dst, &ip[24], 16);
		p->family = AF_INET6;
		l4 = l3 + 40;
	} else {
		return -1;
	}
	if (bpf_probe_read_kernel(udp, sizeof(udp), l4))
		return -1;
	p->sport = (__u16)udp[0] << 8 | udp[1];
	p->dport = (__u16)udp[2] << 8 | udp[3];
	p->id = (__u16)udp[8] << 8 | udp[9];
	p->flags = (__u16)udp[10] << 8 | udp[11];
	return 0;
}

static __always_inline void dns_egress(struct sk_buff *skb)
{
	struct dns_packet p = {};
	struct dns_query q = {};
	struct dns_request v = {};
	struct sock *sk = BPF_CORE_READ(skb, sk);
	unsigned char *head = BPF_CORE_READ(skb, head);
	__u16 off = BPF_CORE_READ(skb, network_header);

	if (!sk || !head || off == (__u16)~0U)
		return;
	if (parse_dns(head + off, bpf_ntohs(BPF_CORE_READ(skb, protocol)), &p))
		return;
	if (p.dport != DNS_PORT || (p.flags & DNS_FLAG_QR))
		return;

	__builtin_memcpy(q.client, p.src, 16);
	__builtin_memcpy(q.server, p.dst, 16);
	q.client_port = p.sport;
	q.id = p.id;
	q.family = p.family;

	v.start_ns = bpf_ktime_get_ns();
	__builtin_memcpy(v.flow.saddr, p.src, 16);
	__builtin_memcpy(v.flow.daddr, p.dst, 16);
	v.flow.rport = DNS_PORT;
	v.flow.family = p.family;
	v.flow.cgroup_id = sock_cgroup_id(sk);
	/* A retried query keeps its first start, so the latency includes the retries. */
	bpf_map_update_elem(&dns_pending, &q, &v, BPF_NOEXIST);
}

static __always_inline void dns_ingress(struct sk_buff *skb)
{
	struct dns_packet p = {};
	struct dns_query q = {};
	struct dns_request *pending, v;
	__u64 now;

	if (parse_dns(BPF_CORE_READ(skb, data), bpf_ntohs(BPF_CORE_READ(skb, protocol)), &p))
		return;
	if (p.sport != DNS_PORT || !(p.flags & DNS_FLAG_QR))
		return;

	__builtin_memcpy(q.client, p.dst, 16);
	__builtin_memcpy(q.server, p.src, 16);
	q.client_port = p.dport;
	q.id = p.id;
	q.family = p.family;

	pending = bpf_map_lookup_elem(&dns_pending, &q);
	if (!pending)
		return;
	now = bpf_ktime_get_ns();
	v = *pending;
	/* Only the CPU that removes the request records it. */
	if (bpf_map_delete_elem(&dns_pending, &q))
		return;
	v.flow.tag = p.flags & DNS_RCODE_MASK;
	hist_record(&dns_latency, &v.flow, (now - v.start_ns) / 1000);
}

SEC("tp_btf/net_dev_queue")
int BPF_PROG(handle_dns_egress, struct sk_buff *skb)
{
	dns_egress(skb);
	return 0;
}

SEC("tp_btf/netif_receive_skb")
int BPF_PROG(handle_dns_ingress, struct sk_buff *skb)
{
	dns_ingress(skb);
	return 0;
}

/* For kernels without built-in BTF (see connect.bpf.c). */
SEC("raw_tp/net_dev_queue")
int BPF_PROG(handle_dns_egress_raw, struct sk_buff *skb)
{
	dns_egress(skb);
	return 0;
}

SEC("raw_tp/netif_receive_skb")
int BPF_PROG(handle_dns_ingress_raw, struct sk_buff *skb)
{
	dns_ingress(skb);
	return 0;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
