# tcplens documentation

| Page | What it covers |
| --- | --- |
| [Getting started](./getting-started.md) | Build and run the agent on one host, see your first metrics |
| [Installation](./installation.md) | Helm chart, plain manifests, Prometheus and Grafana, single host, upgrades |
| [Configuration](./configuration.md) | Every flag, environment variable and Helm value |
| [Features](./features/) | One page per feature: what it measures, kernel source, metrics, example queries |
| [Grafana dashboard](./grafana.md) | The panels, how to read them, alert rules |
| [Security](./security.md) | Capabilities, RBAC, what is collected, verifying releases |
| [Releasing](./releasing.md) | For maintainers: how a release is cut and published |
| [Troubleshooting](./troubleshooting.md) | Start-up errors, missing or odd metrics, Prometheus and Grafana |
| [Compatibility](./compatibility.md) | Kernels, distributions, Kubernetes, CNIs, what is tested |
| [Performance](./performance.md) | Measured overhead of the agent |
| [Development](./development.md) | Layout, building, every level of tests, benchmarks |
| [Architecture](./architecture.md) | How kernel hooks, BPF maps and the agent fit together |
| [Metrics reference](./metrics.md) | Every metric, label and label value (generated) |

Every user-facing feature has its own page under [`features/`](./features/).
