/* SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause) */
/* Shared types and helpers for tcplens eBPF programs. */
#ifndef __TCPLENS_COMMON_H__
#define __TCPLENS_COMMON_H__

#include "vmlinux.h"
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_core_read.h>
#include <bpf/bpf_endian.h>

#define AF_INET 2
#define AF_INET6 10
#define IPPROTO_TCP 6

/* TCP states (include/net/tcp_states.h). */
enum {
	TCP_ESTABLISHED = 1,
	TCP_SYN_SENT,
	TCP_SYN_RECV,
	TCP_FIN_WAIT1,
	TCP_FIN_WAIT2,
	TCP_TIME_WAIT,
	TCP_CLOSE,
	TCP_CLOSE_WAIT,
	TCP_LAST_ACK,
	TCP_LISTEN,
	TCP_CLOSING,
	TCP_NEW_SYN_RECV,
};

/* Default size of per-flow maps. User space overrides it before loading. */
#define TCPLENS_MAX_FLOWS 65536

/*
 * A TCP flow as seen from the local socket. Addresses are stored in network byte order; IPv4
 * addresses use the first 4 bytes. Ports are in host byte order. The padding is explicit so
 * the key hashes the same on every architecture.
 *
 * tag is a per-map attribute that splits a flow further: the TCP state for retransmits, the
 * result for connect latency, the event for connection counters and the direction for resets.
 * flow_key_from_sock sets it to the socket state.
 *
 * cgroup_id is the cgroup v2 id of the socket (the inode number of its cgroup directory), which
 * user space maps to a container and pod. It is 0 when the kernel does not track it.
 */
struct flow_key {
	__u8 saddr[16];
	__u8 daddr[16];
	__u16 lport;
	__u16 rport;
	__u8 family;
	__u8 tag;
	__u8 _pad[2];
	__u64 cgroup_id;
};

/*
 * The cgroup v2 id of the process that created the socket. Accepted sockets inherit the cgroup
 * of their listener. This is read from the socket, never from the current task: most hooks run
 * in softirq context, where the current task is unrelated to the socket.
 */
static __always_inline __u64 sock_cgroup_id(struct sock *sk)
{
	struct cgroup *cgrp;

	if (!bpf_core_field_exists(sk->sk_cgrp_data))
		return 0; /* kernel built without CONFIG_SOCK_CGROUP_DATA */

	if (bpf_core_field_exists(sk->sk_cgrp_data.cgroup)) {
		cgrp = BPF_CORE_READ(sk, sk_cgrp_data.cgroup);
	} else {
		struct sock_cgroup_data___old *old = (void *)&sk->sk_cgrp_data;
		__u64 val = BPF_CORE_READ(old, val);

		if (val & 1)
			return 0; /* holds net_cls/net_prio data instead of a pointer */
		cgrp = (struct cgroup *)(unsigned long)val;
	}
	if (!cgrp)
		return 0;
	if (bpf_core_type_exists(union kernfs_node_id)) {
		struct kernfs_node___old *kn = (void *)BPF_CORE_READ(cgrp, kn);

		return BPF_CORE_READ(kn, id.ino); /* before Linux 5.5 */
	}
	return BPF_CORE_READ(cgrp, kn, id);
}

/*
 * Whether the socket is the server side of its connection. listen() sets the accept backlog of
 * the listening socket, and every socket it accepts is a copy of it that keeps the value.
 * Sockets opened with connect() never listened and keep a backlog of 0. This also covers
 * servers listening on port 0 (a port chosen by the kernel).
 */
static __always_inline bool sock_is_server(struct sock *sk)
{
	return BPF_CORE_READ_BITFIELD_PROBED(sk, sk_max_ack_backlog) != 0;
}

/*
 * Fill key from a socket. The client's port is ephemeral, a new one for every connection, so it
 * is zeroed: lport for client sockets, rport for server sockets. All connections between the
 * same addresses to the same service port then share one map entry, which keeps maps small
 * and their churn low however many connections a host opens. The zeroed side also tells user
 * space the role of the socket. Returns 0 on success, -1 for families we do not track.
 */
static __always_inline int flow_key_from_sock(struct sock *sk, struct flow_key *key)
{
	__u16 family = BPF_CORE_READ(sk, __sk_common.skc_family);

	/*
	 * Explicit sizes: BPF_CORE_READ_INTO copies sizeof(*dst), which is a single byte when the
	 * destination is a byte array.
	 */
	if (family == AF_INET) {
		bpf_core_read(key->saddr, 4, &sk->__sk_common.skc_rcv_saddr);
		bpf_core_read(key->daddr, 4, &sk->__sk_common.skc_daddr);
	} else if (family == AF_INET6) {
		bpf_core_read(key->saddr, 16, &sk->__sk_common.skc_v6_rcv_saddr);
		bpf_core_read(key->daddr, 16, &sk->__sk_common.skc_v6_daddr);
	} else {
		return -1;
	}

	key->family = (__u8)family;
	key->lport = BPF_CORE_READ(sk, __sk_common.skc_num);
	/*
	 * The kernel releases the local port (skc_num = 0) before it reports the move to CLOSE.
	 * inet_sport still holds it.
	 */
	if (key->lport == 0)
		key->lport = bpf_ntohs(BPF_CORE_READ((struct inet_sock *)sk, inet_sport));
	key->rport = bpf_ntohs(BPF_CORE_READ(sk, __sk_common.skc_dport));
	if (sock_is_server(sk))
		key->rport = 0;
	else
		key->lport = 0;
	key->tag = BPF_CORE_READ(sk, __sk_common.skc_state);
	key->cgroup_id = sock_cgroup_id(sk);
	return 0;
}

/*
 * Add delta to a per-CPU counter map. Per-CPU values need no atomics; the retry covers the race
 * where another CPU creates the entry between our lookup and insert.
 */
static __always_inline void percpu_counter_add(void *map, const void *key, __u64 delta)
{
	__u64 *val = bpf_map_lookup_elem(map, key);
	if (val) {
		*val += delta;
		return;
	}
	if (bpf_map_update_elem(map, key, &delta, BPF_NOEXIST) == 0)
		return;
	val = bpf_map_lookup_elem(map, key);
	if (val)
		*val += delta;
}

#endif /* __TCPLENS_COMMON_H__ */
