# Contributing to tcplens

Thanks for taking the time to contribute! Bug reports, docs fixes, new metrics and kernel
compatibility reports are all welcome.

## Ways to help

- **Report a bug** with the [bug report template](https://github.com/mehdi124/tcplens/issues/new?template=bug_report.yml).
  Include your kernel version (`uname -r`), distribution and Kubernetes version.
- **Suggest a feature** with the [feature request template](https://github.com/mehdi124/tcplens/issues/new?template=feature_request.yml).
- **Pick an issue** labelled [`good first issue`](https://github.com/mehdi124/tcplens/labels/good%20first%20issue)
  or [`help wanted`](https://github.com/mehdi124/tcplens/labels/help%20wanted).

For larger changes, open an issue first so we can agree on the approach before you write code.

## Development setup

You need Go (see `go.mod`), `make`, and for eBPF work a Linux machine with clang/LLVM and kernel
BTF. On macOS, `make dev-vm` starts a Linux VM with everything installed (requires
[Lima](https://lima-vm.io)), and `make dev-shell` opens a shell in it.

```bash
make help        # list all targets
make lint        # golangci-lint
make test        # unit tests with the race detector
make build       # build bin/tcplens-agent
make generate    # regenerate Go bindings for eBPF programs (Linux, clang)
make docs        # regenerate docs/metrics.md after changing a metric
```

## Pull requests

1. Fork the repository and create a branch from `main`.
2. Keep each pull request focused on one change.
3. Add or update tests. A bug fix should come with a test that fails without the fix.
4. Every user-facing feature needs a page in [`docs/features/`](docs/features/) and, if it changes
   what users see, an update to the README.
5. Run `make lint test` before pushing. CI runs the same checks plus end-to-end tests.

### Commit messages

We use [Conventional Commits](https://www.conventionalcommits.org/). The changelog is generated
from them.

```
feat(bpf): count TCP resets by direction
fix: keep pod labels when a pod restarts with the same IP
docs: add PromQL examples for connect latency
```

Common types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`.
Breaking changes (for example renaming a metric) add `!` after the type: `feat!: ...`.

## Code guidelines

- Go code is formatted with `gofmt`/`goimports` and must pass `golangci-lint`.
- Keep packages small and test them through interfaces: kernel maps, Kubernetes clients and clocks
  are injected so unit tests run without root or a cluster.
- eBPF C code: no unbounded loops, keep the stack small, use CO-RE (`BPF_CORE_READ`), and prefer
  tracepoints over kprobes when both exist.
- Metric names and labels are a public contract. Discuss changes in an issue first.

## Code of conduct

This project follows our [Code of Conduct](CODE_OF_CONDUCT.md). By participating you agree to
uphold it.
