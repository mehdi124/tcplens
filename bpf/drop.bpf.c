// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * Count dropped TCP packets per flow and drop reason.
 *
 * Hook, attached as tp_btf:
 *   skb:kfree_skb  the kernel frees a packet it did not deliver, with an enum skb_drop_reason
 *                  (Linux 5.17+; older kernels have no reason argument and the program does
 *                  not load). consume_skb, for packets that were delivered, is a different
 *                  tracepoint.
 *
 * There is no fentry fallback: the function behind the tracepoint was kfree_skb_reason until
 * Linux 6.10 and sk_skb_reason_drop since.
 *
 * Which flow a drop belongs to:
 *   - The packet belongs to a connected TCP socket (skb->sk): the flow of that socket, as in
 *     the other programs. Covers drops on the send path and drops after socket lookup on the
 *     receive path.
 *   - Otherwise the IP header is read and the packet is taken as received: the local address
 *     is its destination. A listening socket only contributes its cgroup.
 *
 * Only the IP header is read, never the payload. Both ports are zeroed: drops without a socket
 * include port scans, so ports would be unbounded. The tag is the drop reason, clamped to
 * DROP_REASON_OTHER: reasons are below 255 in every kernel so far, but subsystem reasons set
 * high bits.
 */
#include "common.h"
#include <bpf/bpf_tracing.h>

#define ETH_P_IP 0x0800
#define ETH_P_IPV6 0x86DD
#define DROP_REASON_OTHER 255

struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, __u64);
} drops SEC(".maps");

/* Full sockets only: request and time-wait sockets share sock_common but nothing after it. */
static __always_inline bool sock_is_full_tcp(struct sock *sk, __u8 *state)
{
	*state = BPF_CORE_READ(sk, __sk_common.skc_state);
	if (*state == TCP_TIME_WAIT || *state == TCP_NEW_SYN_RECV)
		return false;
	return BPF_CORE_READ(sk, sk_protocol) == IPPROTO_TCP;
}

/* Fill key from the IP header of a received packet. Returns 0 for TCP over IPv4 or IPv6. */
static __always_inline int flow_key_from_headers(struct sk_buff *skb, struct flow_key *key)
{
	__u16 proto = bpf_ntohs(BPF_CORE_READ(skb, protocol));
	__u16 off = BPF_CORE_READ(skb, network_header);
	unsigned char *head = BPF_CORE_READ(skb, head);
	__u8 hdr[40];

	if (off == (__u16)~0U || !head)
		return -1;

	if (proto == ETH_P_IP) {
		if (bpf_probe_read_kernel(hdr, 20, head + off))
			return -1;
		if (hdr[0] >> 4 != 4 || hdr[9] != IPPROTO_TCP)
			return -1;
		__builtin_memcpy(key->saddr, &hdr[16], 4); /* local = destination */
		__builtin_memcpy(key->daddr, &hdr[12], 4);
		key->family = AF_INET;
	} else if (proto == ETH_P_IPV6) {
		if (bpf_probe_read_kernel(hdr, 40, head + off))
			return -1;
		/* Packets with extension headers before TCP are not counted. */
		if (hdr[0] >> 4 != 6 || hdr[6] != IPPROTO_TCP)
			return -1;
		__builtin_memcpy(key->saddr, &hdr[24], 16);
		__builtin_memcpy(key->daddr, &hdr[8], 16);
		key->family = AF_INET6;
	} else {
		return -1;
	}
	return 0;
}

SEC("tp_btf/kfree_skb")
int BPF_PROG(handle_kfree_skb, struct sk_buff *skb, void *location, unsigned int reason)
{
	struct flow_key key = {};
	struct sock *sk = BPF_CORE_READ(skb, sk);
	__u8 state = 0;
	bool full = sk && sock_is_full_tcp(sk, &state);

	if (full && state != TCP_LISTEN) {
		if (flow_key_from_sock(sk, &key))
			return 0;
	} else {
		if (flow_key_from_headers(skb, &key))
			return 0;
		if (full)
			key.cgroup_id = sock_cgroup_id(sk);
	}
	key.lport = 0;
	key.rport = 0;
	key.tag = reason < DROP_REASON_OTHER ? reason : DROP_REASON_OTHER;
	percpu_counter_add(&drops, &key, 1);
	return 0;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
