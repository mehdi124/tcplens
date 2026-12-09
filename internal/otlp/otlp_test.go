package otlp

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	colmetricpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	metricpb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// receiver collects every exported request.
type receiver struct {
	colmetricpb.UnimplementedMetricsServiceServer
	mu       sync.Mutex
	requests []*colmetricpb.ExportMetricsServiceRequest
	headers  []http.Header
}

func (r *receiver) Export(_ context.Context, req *colmetricpb.ExportMetricsServiceRequest) (*colmetricpb.ExportMetricsServiceResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	return &colmetricpb.ExportMetricsServiceResponse{}, nil
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/v1/metrics" {
		http.NotFound(w, req)
		return
	}
	body, _ := io.ReadAll(req.Body)
	var m colmetricpb.ExportMetricsServiceRequest
	if err := proto.Unmarshal(body, &m); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	r.headers = append(r.headers, req.Header.Clone())
	r.mu.Unlock()
	_, _ = r.Export(req.Context(), &m)
	w.Header().Set("Content-Type", "application/x-protobuf")
	_, _ = w.Write(nil)
}

// metrics returns every metric received so far by name, and the resource attributes.
func (r *receiver) metrics() (map[string]*metricpb.Metric, map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]*metricpb.Metric{}
	res := map[string]string{}
	for _, req := range r.requests {
		for _, rm := range req.GetResourceMetrics() {
			for _, a := range rm.GetResource().GetAttributes() {
				res[a.GetKey()] = a.GetValue().GetStringValue()
			}
			for _, sm := range rm.GetScopeMetrics() {
				for _, m := range sm.GetMetrics() {
					out[m.GetName()] = m
				}
			}
		}
	}
	return out, res
}

// registry returns a registry with one labeled counter and one histogram.
func registry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "tcplens_tcp_retransmits_total", Help: "h"},
		[]string{"local_workload", "remote_workload"})
	c.WithLabelValues("checkout", "payments").Add(7)
	h := prometheus.NewHistogram(prometheus.HistogramOpts{Name: "tcplens_tcp_rtt_seconds", Help: "h",
		Buckets: []float64{0.001, 0.002}})
	h.Observe(0.0015)
	reg.MustRegister(c, h)
	return reg
}

func checkExport(t *testing.T, r *receiver) {
	t.Helper()
	ms, res := r.metrics()
	c := ms["tcplens_tcp_retransmits_total"]
	if c == nil {
		t.Fatalf("counter not exported; got %v", keys(ms))
	}
	sum := c.GetSum()
	if sum == nil || !sum.GetIsMonotonic() || sum.GetAggregationTemporality() != metricpb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE {
		t.Fatalf("counter is not a cumulative monotonic sum: %v", c)
	}
	dp := sum.GetDataPoints()[0]
	attrs := map[string]string{}
	for _, a := range dp.GetAttributes() {
		attrs[a.GetKey()] = a.GetValue().GetStringValue()
	}
	if dp.GetAsDouble() != 7 || attrs["local_workload"] != "checkout" || attrs["remote_workload"] != "payments" {
		t.Errorf("counter point = %v %v, want 7 with workload attributes", dp.GetAsDouble(), attrs)
	}
	hist := ms["tcplens_tcp_rtt_seconds"].GetHistogram()
	if hist == nil || len(hist.GetDataPoints()) != 1 {
		t.Fatalf("histogram not exported: %v", ms["tcplens_tcp_rtt_seconds"])
	}
	if hp := hist.GetDataPoints()[0]; hp.GetCount() != 1 || len(hp.GetExplicitBounds()) != 2 {
		t.Errorf("histogram point = %v, want 1 value in 2 bounds", hp)
	}
	if res["service.name"] != "tcplens-agent" || res["service.version"] != "v1.2.3" || res["k8s.node.name"] != "node-a" {
		t.Errorf("resource = %v", res)
	}
}

func keys(m map[string]*metricpb.Metric) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func testConfig(endpoint, protocol string) Config {
	return Config{
		Endpoint: endpoint, Protocol: protocol, Interval: time.Hour,
		ServiceVersion: "v1.2.3", Attributes: map[string]string{"k8s.node.name": "node-a"},
		Headers: map[string]string{"Authorization": "Bearer t"},
	}
}

func TestExportHTTP(t *testing.T) {
	r := &receiver{}
	srv := httptest.NewServer(r)
	defer srv.Close()

	// A URL without a path gets /v1/metrics.
	exp, err := Start(t.Context(), testConfig(srv.URL, ProtocolHTTP), registry())
	if err != nil {
		t.Fatal(err)
	}
	if err := exp.Shutdown(t.Context()); err != nil { // Shutdown pushes the last values
		t.Fatal(err)
	}
	checkExport(t, r)
	if got := r.headers[0].Get("Authorization"); got != "Bearer t" {
		t.Errorf("Authorization header = %q", got)
	}
}

func TestExportGRPC(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &receiver{}
	s := grpc.NewServer()
	colmetricpb.RegisterMetricsServiceServer(s, r)
	go func() { _ = s.Serve(ln) }()
	defer s.Stop()

	cfg := testConfig(ln.Addr().String(), ProtocolGRPC)
	cfg.Insecure = true
	exp, err := Start(t.Context(), cfg, registry())
	if err != nil {
		t.Fatal(err)
	}
	if err := exp.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkExport(t, r)
}

func TestExportPeriodically(t *testing.T) {
	r := &receiver{}
	srv := httptest.NewServer(r)
	defer srv.Close()
	cfg := testConfig(srv.URL, ProtocolHTTP)
	cfg.Interval = 20 * time.Millisecond
	exp, err := Start(t.Context(), cfg, registry())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = exp.Shutdown(context.Background()) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		n := len(r.requests)
		r.mu.Unlock()
		if n >= 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d exports in 5s with a 20ms interval", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEnabledAndProtocolFromEnvironment(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	for _, tc := range []struct {
		name     string
		cfg      Config
		enabled  bool
		protocol string
		wantErr  bool
	}{
		{name: "off", cfg: Config{}, protocol: ProtocolHTTP},
		{name: "flag", cfg: Config{Endpoint: "c:4318"}, enabled: true, protocol: ProtocolHTTP},
		{name: "env endpoint", cfg: Config{Getenv: env(map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c:4318"})}, enabled: true, protocol: ProtocolHTTP},
		{name: "metrics env wins", cfg: Config{Getenv: env(map[string]string{
			"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL": "grpc", "OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf",
		})}, protocol: ProtocolGRPC},
		{name: "flag wins over env", cfg: Config{Protocol: "http/protobuf", Getenv: env(map[string]string{"OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"})}, protocol: ProtocolHTTP},
		{name: "bad protocol", cfg: Config{Protocol: "http/json"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.Enabled(); got != tc.enabled {
				t.Errorf("Enabled() = %v, want %v", got, tc.enabled)
			}
			p, err := tc.cfg.ResolvedProtocol()
			if (err != nil) != tc.wantErr || (err == nil && p != tc.protocol) {
				t.Errorf("ResolvedProtocol() = %q, %v; want %q (error %v)", p, err, tc.protocol, tc.wantErr)
			}
		})
	}
}

func TestParseEndpoint(t *testing.T) {
	for _, tc := range []struct {
		in, protocol, want string
		isURL, wantErr     bool
	}{
		{in: "collector:4317", protocol: ProtocolGRPC, want: "collector:4317"},
		{in: "http://collector:4318", protocol: ProtocolHTTP, want: "http://collector:4318/v1/metrics", isURL: true},
		{in: "https://otlp.example.com/otlp/v1/metrics", protocol: ProtocolHTTP, want: "https://otlp.example.com/otlp/v1/metrics", isURL: true},
		{in: "http://collector:4317", protocol: ProtocolGRPC, want: "http://collector:4317", isURL: true},
		{in: "ftp://collector", protocol: ProtocolHTTP, wantErr: true},
	} {
		got, isURL, err := parseEndpoint(tc.in, tc.protocol)
		if (err != nil) != tc.wantErr || got != tc.want || isURL != tc.isURL {
			t.Errorf("parseEndpoint(%q) = %q, %v, %v", tc.in, got, isURL, err)
		}
	}
}

func TestParseHeaders(t *testing.T) {
	h, err := ParseHeaders("Authorization=Bearer abc, x-scope = team-a ,")
	if err != nil || h["Authorization"] != "Bearer abc" || h["x-scope"] != "team-a" || len(h) != 2 {
		t.Errorf("ParseHeaders = %v, %v", h, err)
	}
	if _, err := ParseHeaders("novalue"); err == nil || !strings.Contains(err.Error(), "key=value") {
		t.Errorf("ParseHeaders(novalue) error = %v", err)
	}
}
