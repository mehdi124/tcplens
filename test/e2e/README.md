# End-to-end tests

These tests install the Helm chart on a [kind](https://kind.sigs.k8s.io/) cluster, run real
traffic between pods, inject packet loss and delay with `tc netem`, and check the metrics the
agents export: the same path a user takes, from `helm install` to `/metrics`.

## Run

Needs Docker, kind, kubectl and Helm.

```bash
make e2e
```

This builds the agent image (`ghcr.io/mehdi124/tcplens:e2e`) and the traffic generator image,
creates the kind cluster `tcplens-e2e`, runs the tests and deletes the cluster. A run takes
about three minutes.

| Variable | Default | Description |
| --- | --- | --- |
| `E2E_CLUSTER` | `tcplens-e2e` | kind cluster name |
| `E2E_KEEP_CLUSTER` | | `1` leaves the cluster running after the tests |
| `E2E_REUSE_CLUSTER` | | `1` runs against an existing cluster of that name, and keeps it |
| `E2E_NODE_IMAGE` | kind's default | kind node image, for example `kindest/node:v1.31.0` |
| `E2E_AGENT_IMAGE` | `ghcr.io/mehdi124/tcplens:e2e` | Agent image, loaded from the local Docker daemon |
| `E2E_WORKLOAD_IMAGE` | `tcplens-e2e-workload:dev` | Traffic generator image |
| `E2E_ARTIFACTS` | `test/e2e/_artifacts` | Where logs, events and scrapes go when a test fails |

Iterate on the tests without recreating the cluster:

```bash
make e2e E2E_KEEP_CLUSTER=1                     # first run
E2E_REUSE_CLUSTER=1 go test -tags e2e -count=1 -v -run TestRetransmits ./test/e2e/
```

## What runs in the cluster

| Pod | Does |
| --- | --- |
| `tcplens` DaemonSet | The chart with default values, the local agent image and a 2 s collect interval |
| `e2e/server` | [`workload serve`](./workload/main.go): sends 256 KiB to every connection on port 8080, resets every connection on port 8081 |
| `e2e/client` | `workload client`: every 200 ms downloads from `server:8080`, connects to `server:8081` (reset) and to the Service `closed:80`, whose target port has no listener (refused) |

Traffic sent to the client pod gets 20 ms delay and 5% loss (`tc qdisc ... netem` on the host
side of its veth), so the server's transfers are retransmitted and every round trip takes at
least 20 ms.

## Layout

| Path | Contents |
| --- | --- |
| [`framework/`](./framework/) | Cluster setup, chart install, fault injection, scraping and metric queries |
| [`workload/`](./workload/) | The traffic generator |
| `*_test.go` | The tests, behind the `e2e` build tag so `go test ./...` skips them |

When a test fails, `test/e2e/_artifacts/` has the agent logs, pod list, events and a scrape of
every agent.
