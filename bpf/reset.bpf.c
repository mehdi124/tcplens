// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * Count TCP resets per flow and direction.
 *
 * Hooks, both attached as tp_btf:
 *   tcp:tcp_send_reset     the kernel sends a RST for a socket (aborted connection, data
 *                          arriving after close, SO_LINGER 0, ...)
 *   tcp:tcp_receive_reset  a socket received a valid RST (peer aborted, or a connect was
 *                          refused)
 *
 * tcp_send_reset is also raised for resets sent in reply to packets that match no socket (for
 * example a SYN to a closed port). Those have no socket and are not counted.
 */
#include "common.h"
#include <bpf/bpf_tracing.h>

/* flow_key.tag of resets entries. */
enum reset_direction {
	RESET_SENT = 1,
	RESET_RECEIVED = 2,
};

struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, __u64);
} resets SEC(".maps");

/* Keeps the enum in BTF so bpf2go generates matching Go constants. */
const enum reset_direction *unused_reset_direction __attribute__((unused));

static __always_inline void count_reset(struct sock *sk, __u8 direction)
{
	struct flow_key key = {};

	if (!sk)
		return;
	if (flow_key_from_sock(sk, &key))
		return;
	key.tag = direction;
	percpu_counter_add(&resets, &key, 1);
}

SEC("tp_btf/tcp_send_reset")
int BPF_PROG(handle_send_reset, struct sock *sk)
{
	count_reset(sk, RESET_SENT);
	return 0;
}

SEC("tp_btf/tcp_receive_reset")
int BPF_PROG(handle_receive_reset, struct sock *sk)
{
	count_reset(sk, RESET_RECEIVED);
	return 0;
}

/*
 * Fallbacks. tcp_send_active_reset() only covers resets a socket sends on its own (abort,
 * SO_LINGER 0, close with unread data), not resets sent in reply to unexpected segments.
 */
SEC("fentry/tcp_send_active_reset")
int BPF_PROG(handle_send_reset_fentry, struct sock *sk)
{
	count_reset(sk, RESET_SENT);
	return 0;
}

SEC("fentry/tcp_reset")
int BPF_PROG(handle_receive_reset_fentry, struct sock *sk)
{
	count_reset(sk, RESET_RECEIVED);
	return 0;
}

/* For kernels without built-in BTF: the tracepoints as raw tracepoints (see connect.bpf.c). */
SEC("raw_tp/tcp_send_reset")
int BPF_PROG(handle_send_reset_raw, struct sock *sk)
{
	count_reset(sk, RESET_SENT);
	return 0;
}

SEC("raw_tp/tcp_receive_reset")
int BPF_PROG(handle_receive_reset_raw, struct sock *sk)
{
	count_reset(sk, RESET_RECEIVED);
	return 0;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
