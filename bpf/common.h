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

/* Default size of per-flow maps. User space overrides it before loading. */
#define TCPLENS_MAX_FLOWS 65536

/*
 * A TCP flow as seen from the local socket. Addresses are stored in network byte order; IPv4
 * addresses use the first 4 bytes. Ports are in host byte order. The padding is explicit so
 * the key hashes the same on every architecture.
 */
struct flow_key {
	__u8 saddr[16];
	__u8 daddr[16];
	__u16 lport;
	__u16 rport;
	__u8 family;
	__u8 state;
	__u8 _pad[2];
};

/* Fill a flow key from a socket. Returns 0 on success, -1 for families we do not track. */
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
	key->rport = bpf_ntohs(BPF_CORE_READ(sk, __sk_common.skc_dport));
	key->state = BPF_CORE_READ(sk, __sk_common.skc_state);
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
