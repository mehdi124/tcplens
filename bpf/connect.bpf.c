// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * Measure TCP connect latency and count opened and closed connections.
 *
 * Hook: the sock:inet_sock_set_state tracepoint, attached as tp_btf. It fires on every TCP
 * state change with the old and new state:
 *
 *   CLOSE    -> SYN_SENT     connect() started: remember the time, keyed by socket
 *   SYN_SENT -> ESTABLISHED  handshake done: record the latency (result "ok"), count an open
 *   SYN_SENT -> CLOSE        connect() failed: record the latency with the reason from sk_err
 *   SYN_RECV -> ESTABLISHED  a server accepted a connection: count an open
 *   <open>   -> CLOSE        an established connection ended: count a close
 *
 * The flow key is built at the end of the handshake, because the kernel sets SYN_SENT before
 * it picks the source port.
 */
#include "common.h"
#include "hist.h"
#include <bpf/bpf_tracing.h>

#define ETIMEDOUT 110
#define ECONNREFUSED 111
#define ENETUNREACH 101
#define EHOSTUNREACH 113

/* flow_key.tag of connect_latency entries. */
enum connect_result {
	CONNECT_OK = 1,
	CONNECT_REFUSED = 2,
	CONNECT_TIMEOUT = 3,
	CONNECT_UNREACHABLE = 4,
	CONNECT_CANCELED = 5,
	CONNECT_ERROR = 6,
};

/* flow_key.tag of connections entries. */
enum conn_event {
	CONN_OPENED = 1,
	CONN_CLOSED = 2,
};

/* Start time of connects in progress, keyed by socket address. */
struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, __u64);
	__type(value, __u64);
} connect_start SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, struct hist);
} connect_latency SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, __u64);
} connections SEC(".maps");

/* Unused variables keep the enums in BTF so bpf2go generates matching Go constants. */
const enum connect_result *unused_connect_result __attribute__((unused));
const enum conn_event *unused_conn_event __attribute__((unused));

static __always_inline __u8 connect_result(struct sock *sk)
{
	switch (BPF_CORE_READ(sk, sk_err)) {
	case 0:
		return CONNECT_CANCELED; /* closed by the application before the handshake ended */
	case ECONNREFUSED:
		return CONNECT_REFUSED;
	case ETIMEDOUT:
		return CONNECT_TIMEOUT;
	case ENETUNREACH:
	case EHOSTUNREACH:
		return CONNECT_UNREACHABLE;
	default:
		return CONNECT_ERROR;
	}
}

static __always_inline bool was_open(int state)
{
	switch (state) {
	case TCP_ESTABLISHED:
	case TCP_FIN_WAIT1:
	case TCP_FIN_WAIT2:
	case TCP_TIME_WAIT:
	case TCP_CLOSE_WAIT:
	case TCP_LAST_ACK:
	case TCP_CLOSING:
		return true;
	default:
		return false;
	}
}

static __always_inline void count_event(struct sock *sk, __u8 event)
{
	struct flow_key key = {};

	if (flow_key_from_sock(sk, &key))
		return;
	key.tag = event;
	percpu_counter_add(&connections, &key, 1);
}

static __always_inline void handle_state_change(struct sock *sk, int oldstate, int newstate)
{
	__u64 skaddr = (__u64)sk;

	if (!sk || BPF_CORE_READ_BITFIELD_PROBED(sk, sk_protocol) != IPPROTO_TCP)
		return;

	if (newstate == TCP_SYN_SENT) {
		__u64 now = bpf_ktime_get_ns();

		bpf_map_update_elem(&connect_start, &skaddr, &now, BPF_ANY);
		return;
	}

	if (oldstate == TCP_SYN_SENT) {
		__u64 *start = bpf_map_lookup_elem(&connect_start, &skaddr);

		if (start) {
			__u64 latency_us = (bpf_ktime_get_ns() - *start) / 1000;
			struct flow_key key = {};

			bpf_map_delete_elem(&connect_start, &skaddr);
			if (flow_key_from_sock(sk, &key) == 0) {
				key.tag = newstate == TCP_ESTABLISHED ? CONNECT_OK : connect_result(sk);
				hist_record(&connect_latency, &key, latency_us);
			}
		}
		if (newstate == TCP_ESTABLISHED)
			count_event(sk, CONN_OPENED);
		return;
	}

	if (oldstate == TCP_SYN_RECV && newstate == TCP_ESTABLISHED) {
		count_event(sk, CONN_OPENED);
		return;
	}

	if (newstate == TCP_CLOSE && was_open(oldstate))
		count_event(sk, CONN_CLOSED);
}

SEC("tp_btf/inet_sock_set_state")
int BPF_PROG(handle_set_state, struct sock *sk, int oldstate, int newstate)
{
	handle_state_change(sk, oldstate, newstate);
	return 0;
}

/*
 * Fallback: tcp_set_state() is where TCP changes state. On entry the socket still has its old
 * state, and its local port has not been released yet.
 */
SEC("fentry/tcp_set_state")
int BPF_PROG(handle_set_state_fentry, struct sock *sk, int newstate)
{
	int oldstate = BPF_CORE_READ(sk, __sk_common.skc_state);

	if (oldstate != newstate)
		handle_state_change(sk, oldstate, newstate);
	return 0;
}

/*
 * For kernels without built-in BTF (no tp_btf or fentry), with type information from a BTF
 * file: the same tracepoint as a raw tracepoint, which passes the arguments untyped.
 */
SEC("raw_tp/inet_sock_set_state")
int BPF_PROG(handle_set_state_raw, struct sock *sk, int oldstate, int newstate)
{
	handle_state_change(sk, oldstate, newstate);
	return 0;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
