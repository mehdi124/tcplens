# Development

How the code is laid out, how to build it and how each kind of test runs. For pull request
rules and commit messages, see [CONTRIBUTING.md](../CONTRIBUTING.md).

## Layout

| Path | Contents |
| --- | --- |
| `bpf/` | eBPF C programs and headers (`vmlinux.h`, shared helpers) |
| `internal/bpf/` | Generated Go bindings and objects (bpf2go), loader and attach logic, BPF tests |
| `internal/flow/` | Flow keys and tags shared by the kernel and user space |
| `internal/hist/` | log2 histogram buckets read from BPF maps |
| `internal/collector/` | Periodic map reads, per-CPU merge, deltas into metrics, peer limit |
| `internal/cardinality/` | The per-source peer limit |
| `internal/cgroup/` | cgroup id → pod UID from the host's cgroup file system |
| `internal/kube/` | Informers, workload resolution and the Kubernetes label resolver |
| `internal/metrics/` | Prometheus metrics with series expiry, standalone and Kubernetes label schemas |
| `internal/config/` | Flags and environment variables |
| `internal/server/` | HTTP server: `/metrics`, `/healthz`, `/readyz`, pprof |
| `cmd/tcplens-agent/` | `main`: wires everything together |
| `deploy/` | Helm chart, rendered manifests, Grafana dashboard |
| `test/e2e/` | End-to-end tests on kind |
| `test/bench/` | Overhead benchmark |
| `hack/` | Development VM, builder image, standalone e2e script |

## Build

```bash
make build        # bin/tcplens-agent for the current OS
make build-all    # linux/amd64 and linux/arm64
make image        # container image for the current platform
```

The eBPF objects are generated and committed, so building needs only Go. After changing C code
under `bpf/`, regenerate them on Linux with clang and llvm:

```bash
make generate
```

The [metrics reference](./metrics.md) is generated from the metric definitions in
`internal/metrics`. After adding or changing a metric or label, regenerate it; a unit test fails
while it is out of date:

```bash
make docs
```

On macOS, run Linux-only targets in a privileged container (`make docker-builder` once, then
the `docker-*` targets) or in a Lima VM (`make dev-vm`, `make dev-shell`).

## Tests

| Level | Command | Needs | Runs in CI |
| --- | --- | --- | --- |
| Unit | `make test` | Go | every push |
| Lint | `make lint` | golangci-lint | every push |
| BPF load and attach | `make test-bpf` (`make docker-test-bpf` on macOS) | Linux 5.8+, root | every push |
| Standalone end-to-end | `make e2e-standalone` (`make docker-e2e-standalone`) | Linux, root, iperf3, tc | every push |
| Helm chart | `make helm-lint helm-test` | Helm, helm-unittest plugin | every push |
| Kubernetes end-to-end | `make e2e` | Docker, kind, kubectl, Helm | pull requests and `main` |
| Kernel matrix | [`kernels.yml`](../.github/workflows/kernels.yml) | QEMU, KVM | nightly, and pull requests changing eBPF code |
| Overhead benchmark | `make bench` (`make docker-bench`) | Linux, root | manually, before releases |

Unit tests run without root or a cluster: kernel maps, Kubernetes clients and clocks are
behind interfaces. BPF tests are skipped unless `TCPLENS_BPF_TESTS=1` is set, which
`make test-bpf` does.

The Kubernetes end-to-end tests are described in [`test/e2e/README.md`](../test/e2e/README.md).
To iterate on one test:

```bash
make e2e E2E_KEEP_CLUSTER=1
E2E_REUSE_CLUSTER=1 go test -tags e2e -count=1 -v -run TestResets ./test/e2e/
```

## Benchmark

`make bench` opens 10,000 TCP connections per second over loopback for 30 seconds without and
then with the agent, and reports the agent's user-space CPU, the time spent in its BPF
programs (from `kernel.bpf_stats_enabled`), its memory and the effect on connect latency.
Change the load with `BENCH_RATE` and `BENCH_DURATION`. Results are saved under
`test/bench/results/`; the numbers for the current release are in
[Performance](./performance.md).

## Debugging

- `--enable-pprof` serves `/debug/pprof/`: `go tool pprof http://localhost:9890/debug/pprof/heap`.
- `bpftool prog show` and `bpftool map dump name <map>` show the loaded programs and raw map
  contents (programs are named `handle_*`).
- `cat /sys/kernel/debug/tracing/trace_pipe` shows `bpf_printk` output while debugging C code.
