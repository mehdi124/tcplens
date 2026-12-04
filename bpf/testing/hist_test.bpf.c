// SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause)
/*
 * Test-only program: records the values passed in its context into a histogram, so the Go
 * tests can check that the kernel and user space put every value in the same slot.
 */
#include "common.h"
#include "hist.h"

#define HIST_TEST_VALUES 16

struct hist_test_ctx {
	__u64 values[HIST_TEST_VALUES];
};

struct {
	__uint(type, BPF_MAP_TYPE_PERCPU_HASH);
	__uint(max_entries, 1);
	__type(key, __u32);
	__type(value, struct hist);
} test_hist SEC(".maps");

SEC("syscall")
int record_values(struct hist_test_ctx *ctx)
{
	__u32 key = 0;

	/* Unrolled: the verifier only allows ctx reads at constant offsets. */
#pragma unroll
	for (int i = 0; i < HIST_TEST_VALUES; i++)
		hist_record(&test_hist, &key, ctx->values[i]);
	return 0;
}

char LICENSE[] SEC("license") = "Dual BSD/GPL";
