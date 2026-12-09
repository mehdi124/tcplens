// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * Sample the round-trip time of established TCP connections.
 *
 * Hook: the tcp:tcp_probe tracepoint, attached as tp_btf. It fires at the start of
 * tcp_rcv_established(), i.e. for every segment received on an established connection. The
 * program reads the kernel's smoothed RTT estimate (tcp_sock->srtt_us, stored shifted left by 3)
 * and records it in a per-flow log2 histogram.
 *
 * This is the hottest path tcplens hooks, so only one segment in rtt_sample_rate is sampled,
 * chosen at random. User space sets the rate before loading.
 */
#include "common.h"
#include "hist.h"
#include <bpf/bpf_tracing.h>

/* Sample one received segment in rtt_sample_rate. 1 samples every segment. */
const volatile __u32 rtt_sample_rate = 8;

struct {
	__uint(type, BPF_MAP_TYPE_LRU_PERCPU_HASH);
	__uint(max_entries, TCPLENS_MAX_FLOWS);
	__type(key, struct flow_key);
	__type(value, struct hist);
} rtt SEC(".maps");

static __always_inline void sample_rtt(struct sock *sk)
{
	struct flow_key key = {};
	__u32 srtt_us;

	if (rtt_sample_rate > 1 && bpf_get_prandom_u32() % rtt_sample_rate)
		return;
	if (!sk)
		return;

	srtt_us = BPF_CORE_READ((struct tcp_sock *)sk, srtt_us) >> 3;
	if (!srtt_us)
		return; /* no RTT measured yet */
	if (flow_key_from_sock(sk, &key))
		return;
	key.tag = 0;
	hist_record(&rtt, &key, srtt_us);
}

SEC("tp_btf/tcp_probe")
int BPF_PROG(handle_tcp_probe, struct sock *sk)
{
	sample_rtt(sk);
	return 0;
}

/* Fallback: the function that raises tcp_probe. */
SEC("fentry/tcp_rcv_established")
int BPF_PROG(handle_rcv_established_fentry, struct sock *sk)
{
	sample_rtt(sk);
	return 0;
}

/* For kernels without built-in BTF: the tracepoint as a raw tracepoint (see connect.bpf.c). */
SEC("raw_tp/tcp_probe")
int BPF_PROG(handle_tcp_probe_raw, struct sock *sk)
{
	sample_rtt(sk);
	return 0;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
