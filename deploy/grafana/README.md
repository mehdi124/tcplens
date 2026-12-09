# Grafana dashboard

[`tcplens.json`](./tcplens.json) is the tcplens dashboard: retransmits, RTT, connect latency,
connect failures, resets, drops, connection churn and DNS latency per pod and workload, the
XDP filter, and the health of the agents. It needs Prometheus scraping the agents and Kubernetes mode labels.

Import it in Grafana (Dashboards → New → Import), or let the Helm chart create a ConfigMap for
the Grafana sidecar with `--set grafanaDashboard.enabled=true`.

This file is the source; `make manifests` copies it into the chart. See
[docs/grafana.md](../../docs/grafana.md) for the panels and how to read them.
