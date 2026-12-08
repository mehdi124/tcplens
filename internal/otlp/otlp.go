// Package otlp pushes the agent's metrics to an OpenTelemetry collector over OTLP.
//
// It does not define metrics of its own: a bridge reads the agent's Prometheus registry on
// every export, so OTLP carries exactly what /metrics serves, with the same names and labels
// (as attributes). Counters stay cumulative and histograms keep their bucket bounds.
package otlp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	prombridge "go.opentelemetry.io/contrib/bridges/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"

	"github.com/prometheus/client_golang/prometheus"
)

// Protocols.
const (
	ProtocolGRPC = "grpc"
	ProtocolHTTP = "http/protobuf"
)

// DefaultInterval is how often metrics are pushed.
const DefaultInterval = 30 * time.Second

// Standard OpenTelemetry environment variables that turn export on or pick the protocol when the
// matching tcplens flag is not set. The exporters read the other OTEL_EXPORTER_OTLP_* variables
// (headers, certificates, compression, timeout) themselves.
var (
	endpointEnv = []string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_ENDPOINT"}
	protocolEnv = []string{"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "OTEL_EXPORTER_OTLP_PROTOCOL"}
)

// Config configures the exporter.
type Config struct {
	// Endpoint is host:port or a URL (http://collector:4318). Empty falls back to the
	// OTEL_EXPORTER_OTLP_ENDPOINT variables; if those are empty too, export is off.
	Endpoint string
	// Protocol is grpc or http/protobuf. Empty falls back to OTEL_EXPORTER_OTLP_PROTOCOL, then
	// http/protobuf, the OpenTelemetry default.
	Protocol string
	// Insecure sends without TLS to a host:port endpoint. URLs choose by their scheme.
	Insecure bool
	// Headers are sent with every export, for example an authorization token.
	Headers map[string]string
	// Interval between exports. Defaults to DefaultInterval.
	Interval time.Duration
	// Attributes are added to the OTLP resource, for example k8s.node.name.
	Attributes map[string]string
	// ServiceVersion is the agent version, exported as service.version.
	ServiceVersion string
	// Getenv reads environment variables. Defaults to an empty environment.
	Getenv func(string) string
	// Logger receives export errors. Defaults to slog.Default().
	Logger *slog.Logger
}

// Enabled reports whether export is configured, by flag or by standard environment variable.
func (c Config) Enabled() bool { return c.Endpoint != "" || first(c.getenv(), endpointEnv) != "" }

// ResolvedProtocol returns the protocol to use and checks it.
func (c Config) ResolvedProtocol() (string, error) {
	p := c.Protocol
	if p == "" {
		p = first(c.getenv(), protocolEnv)
	}
	switch p {
	case "":
		return ProtocolHTTP, nil
	case ProtocolGRPC, ProtocolHTTP:
		return p, nil
	default:
		return "", fmt.Errorf("unsupported OTLP protocol %q: want %s or %s", p, ProtocolGRPC, ProtocolHTTP)
	}
}

func (c Config) getenv() func(string) string {
	if c.Getenv == nil {
		return func(string) string { return "" }
	}
	return c.Getenv
}

func first(getenv func(string) string, names []string) string {
	for _, n := range names {
		if v := getenv(n); v != "" {
			return v
		}
	}
	return ""
}

// ParseHeaders parses "key=value,key2=value2". It returns nil for no headers.
func ParseHeaders(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("invalid header %q: want key=value", kv)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// Exporter pushes metrics until Shutdown.
type Exporter struct {
	provider *sdkmetric.MeterProvider
}

// Start begins pushing the metrics of gatherer every Interval. It does not wait for the
// collector: an unreachable collector is logged on each failed export and retried.
func Start(ctx context.Context, cfg Config, gatherer prometheus.Gatherer) (*Exporter, error) {
	if !cfg.Enabled() {
		return nil, errors.New("OTLP export is not configured")
	}
	protocol, err := cfg.ResolvedProtocol()
	if err != nil {
		return nil, err
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Warn("OTLP export failed", "error", err)
	}))

	exporter, err := newExporter(ctx, cfg, protocol)
	if err != nil {
		return nil, fmt.Errorf("create OTLP %s exporter: %w", protocol, err)
	}

	attrs := []attribute.KeyValue{
		attribute.String("service.name", "tcplens-agent"),
		attribute.String("service.version", cfg.ServiceVersion),
	}
	for k, v := range cfg.Attributes {
		if v != "" {
			attrs = append(attrs, attribute.String(k, v))
		}
	}
	// OTEL_RESOURCE_ATTRIBUTES and OTEL_SERVICE_NAME, read by WithFromEnv, override ours.
	res, err := resource.New(ctx, resource.WithAttributes(attrs...), resource.WithHost(), resource.WithFromEnv())
	if err != nil && res == nil {
		return nil, fmt.Errorf("OTLP resource: %w", err)
	}

	reader := sdkmetric.NewPeriodicReader(exporter,
		sdkmetric.WithInterval(cfg.Interval),
		sdkmetric.WithProducer(prombridge.NewMetricProducer(prombridge.WithGatherer(gatherer))))
	return &Exporter{provider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader), sdkmetric.WithResource(res))}, nil
}

// Shutdown pushes the last values and stops.
func (e *Exporter) Shutdown(ctx context.Context) error { return e.provider.Shutdown(ctx) }

// ForceFlush pushes the current values now.
func (e *Exporter) ForceFlush(ctx context.Context) error { return e.provider.ForceFlush(ctx) }

func newExporter(ctx context.Context, cfg Config, protocol string) (sdkmetric.Exporter, error) {
	endpoint, isURL, err := parseEndpoint(cfg.Endpoint, protocol)
	if err != nil {
		return nil, err
	}
	switch protocol {
	case ProtocolGRPC:
		var opts []otlpmetricgrpc.Option
		switch {
		case isURL:
			opts = append(opts, otlpmetricgrpc.WithEndpointURL(endpoint))
		case endpoint != "":
			opts = append(opts, otlpmetricgrpc.WithEndpoint(endpoint))
		}
		if cfg.Insecure && !isURL {
			opts = append(opts, otlpmetricgrpc.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlpmetricgrpc.WithHeaders(cfg.Headers))
		}
		return otlpmetricgrpc.New(ctx, opts...)
	default:
		var opts []otlpmetrichttp.Option
		switch {
		case isURL:
			opts = append(opts, otlpmetrichttp.WithEndpointURL(endpoint))
		case endpoint != "":
			opts = append(opts, otlpmetrichttp.WithEndpoint(endpoint))
		}
		if cfg.Insecure && !isURL {
			opts = append(opts, otlpmetrichttp.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlpmetrichttp.WithHeaders(cfg.Headers))
		}
		return otlpmetrichttp.New(ctx, opts...)
	}
}

// parseEndpoint tells a URL from host:port. A URL for OTLP/HTTP without a path gets the standard
// /v1/metrics path, so http://collector:4318 works as it does for OTEL_EXPORTER_OTLP_ENDPOINT.
func parseEndpoint(endpoint, protocol string) (string, bool, error) {
	if endpoint == "" || !strings.Contains(endpoint, "://") {
		return endpoint, false, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false, fmt.Errorf("invalid OTLP endpoint %q: want host:port or an http(s) URL", endpoint)
	}
	if protocol == ProtocolHTTP && (u.Path == "" || u.Path == "/") {
		u.Path = "/v1/metrics"
	}
	return u.String(), true, nil
}
