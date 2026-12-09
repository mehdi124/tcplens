# bpf

Kernel-side eBPF programs, written in C and compiled with clang into BPF bytecode.

| File | Hook | What it does |
| --- | --- | --- |
| `retransmit.bpf.c` | `tp_btf/tcp_retransmit_skb` | Counts TCP retransmissions per flow |
| `rtt.bpf.c` | `tp_btf/tcp_probe` | Samples the smoothed RTT of received segments into per-flow histograms |
| `reset.bpf.c` | `tp_btf/tcp_send_reset`, `tp_btf/tcp_receive_reset` | Counts resets sent and received per flow |
| `connect.bpf.c` | `tp_btf/inet_sock_set_state` | Connect latency histograms by result, opened and closed connection counters |
| `dns.bpf.c` | `tp_btf/net_dev_queue`, `tp_btf/netif_receive_skb` | DNS request latency by response code, and pending requests for timeouts (opt-in) |
| `drop.bpf.c` | `tp_btf/kfree_skb` | Dropped TCP packets by drop reason |
| `xdp.bpf.c` | `xdp` on `--xdp-interfaces` | Optional source blocklist and per-source rate limit; the only program that drops packets |
| `common.h` | — | Flow key, socket → flow helper, per-CPU counter helper |
| `hist.h` | — | Log2 latency histograms (1 µs … ~8 s, 24 slots) aggregated per CPU |
| `testing/hist_test.bpf.c` | `syscall` (test only) | Lets Go tests check that kernel and user space bucket values identically |

## Headers

- `headers/vmlinux.h` is a **minimal, hand-written** set of kernel types. Every struct is marked
  `preserve_access_index`, so field offsets are relocated at load time against the running
  kernel's BTF (CO-RE). Only the fields tcplens reads are listed, which keeps the repository small
  and makes the kernel dependencies easy to review.
- `headers/bpf/` holds the libbpf helper headers (`bpf_helpers.h`, `bpf_core_read.h`, ...),
  vendored from libbpf so builds do not depend on the host's libbpf version.

## Building

Go bindings and compiled objects are generated with
[bpf2go](https://pkg.go.dev/github.com/cilium/ebpf/cmd/bpf2go) into `internal/bpf` and committed,
so building the agent never needs clang.

```bash
make generate            # Linux with clang
make docker-generate     # anywhere with Docker (uses hack/builder)
```

## Rules

- Prefer stable tracepoints (attached as `tp_btf`) over kprobes. Every tracepoint program has
  a `raw_tp` twin for kernels without built-in BTF; keep the shared logic in helpers that read
  through CO-RE only, since `raw_tp` arguments cannot be dereferenced directly.
- No unbounded loops, keep the stack small, read kernel memory through CO-RE helpers.
- Never read packet payloads. The one exception is the opt-in DNS program, which reads the
  first four bytes of DNS messages (id and flags) and nothing after them.

## License

The eBPF programs are dual-licensed `GPL-2.0-only OR BSD-2-Clause` (the kernel requires a
GPL-compatible license for the helpers they use). The vendored libbpf headers are
`LGPL-2.1 OR BSD-2-Clause`. The rest of tcplens is Apache-2.0.
