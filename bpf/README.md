# bpf

Kernel-side eBPF programs, written in C and compiled with clang into BPF bytecode.

- `headers/` holds `vmlinux.h` (generated with `make vmlinux`) and shared headers.
- Programs use CO-RE (`BPF_CORE_READ`), so one build runs on every supported kernel (5.8+ with BTF).
- Go bindings are generated with [bpf2go](https://pkg.go.dev/github.com/cilium/ebpf/cmd/bpf2go)
  into `internal/bpf` by `make generate`.
