// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * Count TCP retransmissions per flow.
 *
 * Hook: the tcp:tcp_retransmit_skb tracepoint, which fires every time the kernel retransmits a
 * segment (timeout, fast retransmit or tail loss probe). It is attached as a BTF-enabled raw
 * tracepoint (tp_btf), which:
 *   - receives the typed tracepoint arguments (struct sock *, struct sk_buff *, ...) directly,
 *     so it does not depend on the tracepoint's trace-event record layout, which changed in
 *     newer kernels when tcp_retransmit_skb became its own event with an extra err field;
 *   - does not need tracefs or debugfs mounted in the container;
 *   - is cheaper than a classic tracepoint because no trace record is built.
 *
 * Counts are aggregated in a per-CPU LRU hash keyed by flow, so the hot path takes no locks and
 * the map stays bounded.
 */
#include "common.h"
#include <bpf/bpf_tracing.h>

struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, __u64);
} retransmits SEC(".maps");

static __always_inline void count_retransmit(struct sock *sk)
{
	struct flow_key key = {};

	if (!sk)
		return;
	if (flow_key_from_sock(sk, &key))
		return;
	percpu_counter_add(&retransmits, &key, 1);
}

SEC("tp_btf/tcp_retransmit_skb")
int BPF_PROG(handle_retransmit, struct sock *sk)
{
	count_retransmit(sk);
	return 0;
}

/*
 * Fallback for kernels where the tracepoint cannot be attached: the function that raises it.
 * It also runs for retransmits that fail to be sent, so it may count slightly more.
 */
SEC("fentry/tcp_retransmit_skb")
int BPF_PROG(handle_retransmit_fentry, struct sock *sk)
{
	count_retransmit(sk);
	return 0;
}

/* For kernels without built-in BTF: the tracepoint as a raw tracepoint (see connect.bpf.c). */
SEC("raw_tp/tcp_retransmit_skb")
int BPF_PROG(handle_retransmit_raw, struct sock *sk)
{
	count_retransmit(sk);
	return 0;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
