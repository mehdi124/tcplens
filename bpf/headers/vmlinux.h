/* SPDX-License-Identifier: (GPL-2.0-only OR BSD-2-Clause) */
/*
 * Minimal kernel type definitions used by tcplens.
 *
 * Every struct is marked preserve_access_index, so field offsets are relocated at load time
 * against the running kernel's BTF (CO-RE). Only the fields tcplens reads need to exist here,
 * and their order does not have to match the kernel. This keeps the repository small and makes
 * it obvious which kernel fields the programs depend on.
 */
#ifndef __TCPLENS_VMLINUX_H__
#define __TCPLENS_VMLINUX_H__

typedef signed char __s8;
typedef unsigned char __u8;
typedef short __s16;
typedef unsigned short __u16;
typedef int __s32;
typedef unsigned int __u32;
typedef long long __s64;
typedef unsigned long long __u64;

typedef __u8 u8;
typedef __u16 u16;
typedef __u32 u32;
typedef __u64 u64;

typedef __u16 __be16;
typedef __u32 __be32;
typedef __u64 __be64;
typedef __u32 __wsum;

typedef _Bool bool;
enum {
	false = 0,
	true = 1,
};

enum bpf_map_type {
	BPF_MAP_TYPE_HASH = 1,
	BPF_MAP_TYPE_ARRAY = 2,
	BPF_MAP_TYPE_PERCPU_HASH = 5,
	BPF_MAP_TYPE_PERCPU_ARRAY = 6,
	BPF_MAP_TYPE_LRU_HASH = 9,
	BPF_MAP_TYPE_LRU_PERCPU_HASH = 10,
	BPF_MAP_TYPE_LPM_TRIE = 11,
	BPF_MAP_TYPE_RINGBUF = 27,
};

enum {
	BPF_ANY = 0,
	BPF_NOEXIST = 1,
	BPF_EXIST = 2,
};

enum {
	BPF_F_NO_PREALLOC = 1,
};

/* XDP (UAPI, not relocated: the verifier rewrites context accesses). */
enum xdp_action {
	XDP_ABORTED = 0,
	XDP_DROP = 1,
	XDP_PASS = 2,
};

struct xdp_md {
	__u32 data;
	__u32 data_end;
	__u32 data_meta;
	__u32 ingress_ifindex;
	__u32 rx_queue_index;
	__u32 egress_ifindex;
};

#pragma clang attribute push(__attribute__((preserve_access_index)), apply_to = record)

struct in6_addr {
	union {
		__u8 u6_addr8[16];
		__be16 u6_addr16[8];
		__be32 u6_addr32[4];
	} in6_u;
};

struct sock_common {
	__be32 skc_daddr;
	__be32 skc_rcv_saddr;
	__be16 skc_dport;
	__u16 skc_num;
	unsigned short skc_family;
	volatile unsigned char skc_state;
	struct in6_addr skc_v6_daddr;
	struct in6_addr skc_v6_rcv_saddr;
};

struct kernfs_node {
	__u64 id; /* the cgroup id for cgroup directories, also its inode number */
};

/*
 * Before Linux 5.5 the id is a union. The inode number of a cgroup directory, which user space
 * matches against, is ino there.
 */
union kernfs_node_id {
	struct {
		__u32 ino;
		__u32 generation;
	};
	__u64 id;
};

struct kernfs_node___old {
	union kernfs_node_id id;
};

struct cgroup {
	struct kernfs_node *kn;
};

/* Linux 5.15 and newer. */
struct sock_cgroup_data {
	struct cgroup *cgroup;
};

/* Before Linux 5.15: a tagged pointer, with the low bit set when it holds net_cls data. */
struct sock_cgroup_data___old {
	__u64 val;
};

struct sock {
	struct sock_common __sk_common;
	int sk_err;
	__u16 sk_protocol; /* a bitfield before Linux 5.6: read with BPF_CORE_READ_BITFIELD_PROBED */
	__u32 sk_max_ack_backlog; /* __u16 before Linux 5.6: read with BPF_CORE_READ_BITFIELD_PROBED */
	struct sock_cgroup_data sk_cgrp_data;
};

struct inet_sock {
	struct sock sk;
	__be16 inet_sport;
};

struct tcp_sock {
	__u32 srtt_us; /* smoothed RTT << 3, in microseconds */
};

struct sk_buff {
	struct sock *sk;
	unsigned char *head;
	unsigned char *data;  /* the network header on the receive path before it is set */
	__u16 network_header; /* offset from head; ~0 when not set */
	__be16 protocol;      /* ETH_P_* in network byte order */
};

#pragma clang attribute pop

#endif /* __TCPLENS_VMLINUX_H__ */
