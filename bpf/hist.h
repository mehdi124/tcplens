/* SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause) */
/*
 * Log2 latency histograms aggregated in the kernel.
 *
 * Slot i counts values v (in microseconds) with floor(log2(v)) == i, so slot i covers
 * [2^i, 2^(i+1)) us; slot 0 also holds 0. The last slot holds every value at or above
 * 2^(TCPLENS_HIST_SLOTS-1) us. User space turns the slots into Prometheus buckets
 * (internal/hist).
 */
#ifndef __TCPLENS_HIST_H__
#define __TCPLENS_HIST_H__

#include "common.h"

/* 24 slots: 1 us .. ~8.4 s, plus everything above in the last slot. */
#define TCPLENS_HIST_SLOTS 24

struct hist {
	__u64 slots[TCPLENS_HIST_SLOTS];
	__u64 sum_us;
};

static __always_inline __u32 log2_u32(__u32 v)
{
	__u32 r, shift;

	r = (v > 0xFFFF) << 4;
	v >>= r;
	shift = (v > 0xFF) << 3;
	v >>= shift;
	r |= shift;
	shift = (v > 0xF) << 2;
	v >>= shift;
	r |= shift;
	shift = (v > 0x3) << 1;
	v >>= shift;
	r |= shift;
	r |= (v >> 1);
	return r;
}

static __always_inline __u32 log2_u64(__u64 v)
{
	__u32 hi = v >> 32;

	if (hi)
		return log2_u32(hi) + 32;
	return log2_u32((__u32)v);
}

static __always_inline __u32 hist_slot(__u64 v_us)
{
	__u32 slot = log2_u64(v_us);

	if (slot >= TCPLENS_HIST_SLOTS)
		slot = TCPLENS_HIST_SLOTS - 1;
	return slot;
}

/* Record one value in the per-CPU histogram of key, creating the entry if needed. */
static __always_inline void hist_record(void *map, const void *key, __u64 v_us)
{
	struct hist *h = bpf_map_lookup_elem(map, key);
	__u32 slot;

	if (!h) {
		struct hist zero = {};

		/* Fails harmlessly if another CPU created the entry first. */
		bpf_map_update_elem(map, key, &zero, BPF_NOEXIST);
		h = bpf_map_lookup_elem(map, key);
		if (!h)
			return;
	}
	slot = hist_slot(v_us);
	/*
	 * hist_slot already clamps, but older clang (14) can move the clamp where the verifier no
	 * longer sees it and the access is rejected as unbounded. The barrier makes the compiler
	 * forget what it knows about slot, so this check stays next to the access.
	 */
	barrier_var(slot);
	if (slot < TCPLENS_HIST_SLOTS)
		h->slots[slot] += 1;
	h->sum_us += v_us;
}

#endif /* __TCPLENS_HIST_H__ */
