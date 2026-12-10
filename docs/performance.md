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

### With DNS latency (`--dns`)

[DNS latency](./features/dns.md) adds two programs that run on every packet a node sends and
receives, DNS or not, and read its headers. Same machine, 30 seconds per run:

| Load | Agent flags | Time in eBPF programs | Agent user-space CPU |
| --- | --- | --- | --- |
| 10,000 TCP connections/s | default | 3.38% of one core | 0.10% |
| 10,000 TCP connections/s | `--dns` | 4.42% of one core | 0.43% |
| 5,000 DNS queries/s over UDP | default | 0.00% | 0.13% |
| 5,000 DNS queries/s over UDP | `--dns` | 0.94% of one core | 0.17% |

- On traffic that is not DNS, `--dns` costs about 1 µs of kernel time per TCP connection
  (handshake, 1 KiB of data and close), for checking each packet and letting it go.
- Each DNS query and its answer cost about 1.9 µs, matched and recorded in the kernel.
- Neither load's rate changed, and no query failed. Memory stayed at 21–24 MiB.

The cost grows with packets per second rather than with DNS traffic, which is why `--dns` is
off by default. On nodes moving millions of packets per second, measure it there before turning
it on.

## What drives the cost

| Factor | Effect | Setting |
| --- | --- | --- |
| New connections per second | Each state change runs a small program | — |
| Received segments | RTT is sampled on one received segment in N | `--rtt-sample-rate` (default 8, `0` disables RTT) |
| Distinct peers and services | Map entries and series | `--max-peers`, `--max-flows`, `--idle-timeout` |
| Pods on the node (Kubernetes) | Series per pod; informer cache size grows with the cluster | — |
| Collection interval | Map reads per second | `--collect-interval` (default 5 s) |
| Packets per second, with `--dns` | Two programs run for every packet sent and received and read its headers; [measured above](#with-dns-latency---dns) | `--dns` (default off) |

Bulk transfers on long-lived connections cost almost nothing: there are no per-byte hooks, and
retransmit and reset hooks only run when those events happen.

## Reproduce

```bash
make bench                       # Linux, as root
make docker-bench                # macOS, in a privileged container
make bench BENCH_RATE=50000 BENCH_DURATION=60
make docker-bench BENCH_AGENT_ARGS=--dns              # TCP load, agent with DNS latency
make docker-bench BENCH_MODE=dns BENCH_RATE=5000 BENCH_AGENT_ARGS=--dns   # DNS queries
```

Results are written to `test/bench/results/`. Please include them, with `uname -r` and the CPU
model, when you report a performance problem.
