# OTLP export

tcplens can push its metrics to an [OpenTelemetry](https://opentelemetry.io) collector over
OTLP, for backends that take OTLP rather than scraping Prometheus: an OpenTelemetry Collector,
Grafana Alloy or Mimir, Datadog, Honeycomb, New Relic, Elastic and others.

OTLP export is off by default and runs next to `/metrics`, which is always served: you can
scrape and push at the same time.

## Turn it on

Helm:

```bash
helm upgrade --install tcplens tcplens/tcplens -n tcplens \
  --set otlp.endpoint=http://otel-collector.observability:4318
```

gRPC instead of HTTP, with a token kept in a Secret:

```bash
kubectl -n tcplens create secret generic otlp-auth \
  --from-literal=headers='Authorization=Bearer <token>'
helm upgrade --install tcplens tcplens/tcplens -n tcplens \
  --set otlp.endpoint=otlp.example.com:4317 \
  --set otlp.protocol=grpc \
  --set otlp.headersSecret.name=otlp-auth \
  --set otlp.headersSecret.key=headers
```

Standalone:

```bash
sudo ./bin/tcplens-agent --otlp-endpoint http://localhost:4318
```

The standard `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL` and related variables
work too, so an environment already set up for OpenTelemetry needs no tcplens flags. All
settings: [configuration](../configuration.md#otlp-export).

## What is sent

Exactly what `/metrics` serves, every `--otlp-interval` (30 s by default) and once more on
shutdown:

| Prometheus | OTLP |
| --- | --- |
| Metric name, for example `tcplens_tcp_retransmits_total` | Same name |
| Labels | Data point attributes with the same names and values |
| Counter | Cumulative, monotonic sum |
| Histogram (`_bucket`, `_sum`, `_count`) | Explicit-bucket histogram with the same bounds (see [histogram buckets](../metrics.md#histogram-buckets)) |
| Gauge | Gauge |

Every export carries these resource attributes:

| Attribute | Value |
| --- | --- |
| `service.name` | `tcplens-agent` (override with `OTEL_SERVICE_NAME`) |
| `service.version` | The agent version |
| `k8s.node.name` | The node, set by the Helm chart from `spec.nodeName` |
| `host.name` | The host name (in a pod, the pod name) |

Add your own with `OTEL_RESOURCE_ATTRIBUTES`, for example `k8s.cluster.name=prod-eu`
(`agent.extraEnv` in the chart).

Metric names keep the Prometheus `_total` and `_seconds` suffixes, so dashboards and alerts work
the same whether the metrics were scraped or pushed. Backends that translate OTLP back into
Prometheus (Mimir, Prometheus' OTLP receiver) may add or strip suffixes depending on their
settings.

## How it works

The [OpenTelemetry Prometheus bridge](https://pkg.go.dev/go.opentelemetry.io/contrib/bridges/prometheus)
reads the agent's Prometheus registry on every export and hands the result to the OTLP
exporter. There is no second set of metric definitions, so OTLP and `/metrics` cannot disagree.
Code: [`internal/otlp`](../../internal/otlp/).

## Errors

The agent does not wait for the collector to start. A failed export is logged as a warning
(`"OTLP export failed"`) and the next one is tried on schedule; because counters are cumulative,
no counts are lost, only resolution. An invalid endpoint or protocol stops the agent at startup.

## Limits

- Values are pushed at most once per `--otlp-interval`; for live debugging, use `/metrics`.
- The cardinality of what is pushed is the same as what is scraped; the
  [peer limit](./cardinality.md) applies to both.
