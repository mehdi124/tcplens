// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * Optional packet filter: a source address blocklist and a per-source rate limit, attached
 * with XDP to the interfaces named by --xdp-interfaces. Unlike every other tcplens program it
 * can drop packets; it is not loaded unless configured.
 *
 * For each received IPv4 or IPv6 packet (one 802.1Q/802.1ad tag allowed):
 *   1. The longest prefix in xdp_rules_v4 / xdp_rules_v6 matching the source address decides:
 *      RULE_BLOCK drops the packet, RULE_ALLOW passes it without rate limiting.
 *   2. Otherwise, with rate_limit set, packets per source address are counted in 1-second
 *      windows; packets beyond rate_limit in a window are dropped.
 *   3. Everything else, including non-IP packets, passes.
 * With dry_run set nothing is dropped, but the verdicts are counted as if it were.
 *
 * Only the Ethernet, VLAN and IP headers are read. Verdicts are counted per interface in
 * xdp_stats. The window counter is updated without a lock, so concurrent packets of one source
 * on several CPUs can let a few more through than the limit.
 */
#include "common.h"

#define ETH_P_IP 0x0800
#define ETH_P_IPV6 0x86DD
#define ETH_P_8021Q 0x8100
#define ETH_P_8021AD 0x88A8
#define NSEC_PER_SEC 1000000000ULL

#define TCPLENS_MAX_RULES 65536
#define TCPLENS_MAX_SOURCES 65536

enum xdp_rule {
	RULE_NONE = 0,
	RULE_BLOCK = 1,
	RULE_ALLOW = 2,
};

enum xdp_verdict {
	VERDICT_PASSED = 0,
	VERDICT_BLOCKED = 1,
	VERDICT_RATE_LIMITED = 2,
};

struct lpm_v4 {
	__u32 prefixlen;
	__u8 addr[4];
};

struct lpm_v6 {
	__u32 prefixlen;
	__u8 addr[16];
};

struct xdp_source {
	__u8 addr[16];
	__u8 family;
	__u8 _pad[3];
};

struct xdp_window {
	__u64 start_ns;
	__u64 packets;
};

struct xdp_stat_key {
	__u32 ifindex;
	__u32 verdict;
};

struct {
	__uint(type, BPF_MAP_TYPE_LPM_TRIE);
	__uint(max_entries, TCPLENS_MAX_RULES);
	__uint(map_flags, BPF_F_NO_PREALLOC);
	__type(key, struct lpm_v4);
	__type(value, __u8);
} xdp_rules_v4 SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_LPM_TRIE);
	__uint(max_entries, TCPLENS_MAX_RULES);
	__uint(map_flags, BPF_F_NO_PREALLOC);
	__type(key, struct lpm_v6);
	__type(value, __u8);
} xdp_rules_v6 SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, TCPLENS_MAX_SOURCES);
	__type(key, struct xdp_source);
	__type(value, struct xdp_window);
} xdp_windows SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_PERCPU_HASH);
	__uint(max_entries, 1024);
	__type(key, struct xdp_stat_key);
	__type(value, __u64);
} xdp_stats SEC(".maps");

/* Set by user space before loading. */
const volatile __u64 rate_limit = 0; /* packets per second per source; 0 disables */
const volatile __u8 dry_run = 0;

/* Keep the enums in BTF so bpf2go generates matching Go constants. */
const enum xdp_rule *unused_xdp_rule __attribute__((unused));
const enum xdp_verdict *unused_xdp_verdict __attribute__((unused));

static __always_inline void count(__u32 ifindex, __u32 verdict)
{
	struct xdp_stat_key key = {.ifindex = ifindex, .verdict = verdict};

	percpu_counter_add(&xdp_stats, &key, 1);
}

/* Whether src has sent more than rate_limit packets in the current 1-second window. */
static __always_inline bool over_limit(struct xdp_source *src)
{
	__u64 now = bpf_ktime_get_ns();
	struct xdp_window *w = bpf_map_lookup_elem(&xdp_windows, src);

	if (!w) {
		struct xdp_window fresh = {.start_ns = now, .packets = 1};

		bpf_map_update_elem(&xdp_windows, src, &fresh, BPF_NOEXIST);
		return 1 > rate_limit;
	}
	if (now - w->start_ns >= NSEC_PER_SEC) {
		w->start_ns = now;
		w->packets = 1;
		return 1 > rate_limit;
	}
	/* Kernels before 5.12 only have an atomic add that returns nothing, so add, then read.
	 * Concurrent packets may read each other's increments, which only makes the limit apply a
	 * packet or two early. */
	__sync_fetch_and_add(&w->packets, 1);
	return *(volatile __u64 *)&w->packets > rate_limit;
}

SEC("xdp")
int xdp_filter(struct xdp_md *ctx)
{
	__u8 *data = (__u8 *)(long)ctx->data;
	__u8 *end = (__u8 *)(long)ctx->data_end;
	__u32 ifindex = ctx->ingress_ifindex;
	struct xdp_source src = {};
	__u8 *ip = data + 14;
	__u8 rule = RULE_NONE;
	__u8 *r;
	__u16 proto;

	if (data + 14 > end)
		goto pass;
	proto = (__u16)data[12] << 8 | data[13];
	if (proto == ETH_P_8021Q || proto == ETH_P_8021AD) {
		if (data + 18 > end)
			goto pass;
		proto = (__u16)data[16] << 8 | data[17];
		ip = data + 18;
	}

	if (proto == ETH_P_IP) {
		struct lpm_v4 key = {.prefixlen = 32};

		if (ip + 20 > end)
			goto pass;
		__builtin_memcpy(key.addr, ip + 12, 4);
		__builtin_memcpy(src.addr, ip + 12, 4);
		src.family = AF_INET;
		r = bpf_map_lookup_elem(&xdp_rules_v4, &key);
	} else if (proto == ETH_P_IPV6) {
		struct lpm_v6 key = {.prefixlen = 128};

		if (ip + 40 > end)
			goto pass;
		__builtin_memcpy(key.addr, ip + 8, 16);
		__builtin_memcpy(src.addr, ip + 8, 16);
		src.family = AF_INET6;
		r = bpf_map_lookup_elem(&xdp_rules_v6, &key);
	} else {
		goto pass;
	}
	if (r)
		rule = *r;

	if (rule == RULE_BLOCK) {
		count(ifindex, VERDICT_BLOCKED);
		return dry_run ? XDP_PASS : XDP_DROP;
	}
	if (rule != RULE_ALLOW && rate_limit && over_limit(&src)) {
		count(ifindex, VERDICT_RATE_LIMITED);
		return dry_run ? XDP_PASS : XDP_DROP;
	}
pass:
	count(ifindex, VERDICT_PASSED);
	return XDP_PASS;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
