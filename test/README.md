# test

| Directory | What | How to run |
| --- | --- | --- |
| `bpf/` | Loads every eBPF program on a real kernel | `make test-bpf` (Linux, root) |
| `e2e/` | kind cluster + Helm chart + injected packet loss and delay | `make test-e2e` |
| `bench/` | Agent overhead under load | `make bench` |

Unit tests live next to the code they test and run with `make test`.
