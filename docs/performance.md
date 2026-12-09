# Performance

tcplens is meant to stay on in production. The kernel programs count events into per-CPU maps
and keep one entry per peer and service port, not per connection or per packet; the agent reads
those maps every few seconds. Nothing is copied to user space per packet.

| | Budget |
| --- | --- |
| Agent CPU | < 1% of one core at 10,000 new connections/s |
| Agent memory | < 100 MiB resident |
| Kernel map memory | < 32 MiB with default settings |

## Measured overhead

`make bench` ([`test/bench`](../test/bench/)) opens 10,000 TCP connections per second over
loopback for 30 seconds, without and then with the agent. Each connection is a full handshake,
a 1 KiB response and a close, so it passes every hook tcplens attaches to.

Linux 6.18, 2 CPUs (Docker Desktop VM on Apple silicon), default agent settings:

| | Without agent | With agent |
| --- | --- | --- |
| Connections/s reached | 9,996 | 9,997 |
| Connect p50 | 95 µs | 104 µs |
| Connect p99 | 1,441 µs | 1,361 µs |

| Agent cost | Value |
| --- | --- |
| User-space CPU | 0.10% of one core |
| Time in eBPF programs | 3.35% of one core, about 3.4 µs per connection over both ends |
| Resident memory | 25 MiB (34 MiB peak) |

The time in eBPF programs is measured with `kernel.bpf_stats_enabled`, which itself adds
timing to every program run, so the real cost is lower. It is spread over the CPUs that handle
the traffic and scales with connections and received segments, not with bytes. A host opening
1,000 connections per second spends a tenth of it.

The load's own throughput and latency did not change measurably: the differences above are
within the run-to-run noise of a loopback benchmark.

## What drives the cost

| Factor | Effect | Setting |
| --- | --- | --- |
| New connections per second | Each state change runs a small program | — |
| Received segments | RTT is sampled on one received segment in N | `--rtt-sample-rate` (default 8, `0` disables RTT) |
| Distinct peers and services | Map entries and series | `--max-peers`, `--max-flows`, `--idle-timeout` |
| Pods on the node (Kubernetes) | Series per pod; informer cache size grows with the cluster | — |
| Collection interval | Map reads per second | `--collect-interval` (default 5 s) |
| Packets per second, with `--dns` | Two programs run for every packet sent and received and read its IP header; the measurements above are without it | `--dns` (default off) |

Bulk transfers on long-lived connections cost almost nothing: there are no per-byte hooks, and
retransmit and reset hooks only run when those events happen.

## Reproduce

```bash
make bench                       # Linux, as root
make docker-bench                # macOS, in a privileged container
make bench BENCH_RATE=50000 BENCH_DURATION=60
```

Results are written to `test/bench/results/`. Please include them, with `uname -r` and the CPU
model, when you report a performance problem.
