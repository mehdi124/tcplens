package config

import (
	"errors"
	"flag"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse(nil, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		ListenAddress:      ":9890",
		MetricsPath:        "/metrics",
		CollectInterval:    5 * time.Second,
		MaxFlows:           65536,
		RTTSampleRate:      8,
		MaxPeers:           50,
		IdleTimeout:        15 * time.Minute,
		AttachMode:         "auto",
		LogLevel:           slog.LevelInfo,
		EphemeralRangePath: "/proc/sys/net/ipv4/ip_local_port_range",
		Kubernetes:         "auto",
		CgroupRoot:         "/sys/fs/cgroup",
		OTLPInterval:       30 * time.Second,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("defaults:\n got %+v\nwant %+v", cfg, want)
	}
}

func TestParseFlagsAndEnv(t *testing.T) {
	cfg, err := Parse(
		[]string{"--listen-address", "127.0.0.1:9000", "--log-level=debug"},
		env(map[string]string{
			"TCPLENS_LISTEN_ADDRESS":   ":1111", // the flag wins
			"TCPLENS_COLLECT_INTERVAL": "2s",
			"TCPLENS_MAX_FLOWS":        " 4096 ",
			"TCPLENS_ENABLE_PPROF":     "true",
			"TCPLENS_METRICS_PATH":     "/m",
			"TCPLENS_ATTACH_MODE":      "raw_tp",
			"TCPLENS_KERNEL_BTF":       "/var/lib/tcplens/btf",
			"TCPLENS_DNS":              "true",
			"TCPLENS_VERSION":          "true", // ignored
		}),
		io.Discard,
	)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddress != "127.0.0.1:9000" || cfg.LogLevel != slog.LevelDebug ||
		cfg.CollectInterval != 2*time.Second || cfg.MaxFlows != 4096 || !cfg.EnablePprof ||
		cfg.MetricsPath != "/m" || cfg.AttachMode != "raw_tp" || cfg.KernelBTF != "/var/lib/tcplens/btf" || !cfg.DNS || cfg.ShowVersion {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestParseOTLP(t *testing.T) {
	cfg, err := Parse(
		[]string{"--otlp-endpoint", "collector:4317", "--otlp-protocol=grpc", "--otlp-insecure"},
		env(map[string]string{"TCPLENS_OTLP_HEADERS": "Authorization=Bearer x", "TCPLENS_OTLP_INTERVAL": "10s"}),
		io.Discard,
	)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OTLPEndpoint != "collector:4317" || cfg.OTLPProtocol != "grpc" || !cfg.OTLPInsecure ||
		cfg.OTLPHeaders["Authorization"] != "Bearer x" || cfg.OTLPInterval != 10*time.Second {
		t.Errorf("unexpected OTLP config: %+v", cfg)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string
	}{
		{"unknown flag", []string{"--nope"}, nil, "flag provided but not defined"},
		{"positional args", []string{"extra"}, nil, "unexpected arguments: extra"},
		{"bad log level", []string{"--log-level", "loud"}, nil, `invalid log level "loud"`},
		{"bad env duration", nil, map[string]string{"TCPLENS_COLLECT_INTERVAL": "soon"}, "invalid TCPLENS_COLLECT_INTERVAL"},
		{"bad env bool", nil, map[string]string{"TCPLENS_ENABLE_PPROF": "maybe"}, "invalid TCPLENS_ENABLE_PPROF"},
		{"bad listen address", []string{"--listen-address", "9890"}, nil, "invalid listen address"},
		{"relative metrics path", []string{"--metrics-path", "metrics"}, nil, "must start with /"},
		{"metrics path clash", []string{"--metrics-path", "/healthz"}, nil, "clashes"},
		{"metrics path pprof clash", []string{"--metrics-path", "/debug/m"}, nil, "clashes"},
		{"metrics path pattern", []string{"--metrics-path", "/{x}"}, nil, "invalid characters"},
		{"interval too short", []string{"--collect-interval", "10ms"}, nil, "below the minimum"},
		{"too few flows", []string{"--max-flows", "10"}, nil, "max flows 10"},
		{"too many flows", []string{"--max-flows", "99999999"}, nil, "max flows 99999999"},
		{"rtt sample rate too high", []string{"--rtt-sample-rate", "99999999"}, nil, "rtt sample rate"},
		{"bad attach mode", []string{"--attach-mode", "kprobe"}, nil, "unknown attach mode"},
		{"xdp rules without interfaces", []string{"--xdp-rules", "/r"}, nil, "need --xdp-interfaces"},
		{"xdp interfaces without rules", []string{"--xdp-interfaces", "eth0"}, nil, "needs --xdp-rules or --xdp-rate-limit"},
		{"too many peers", []string{"--max-peers", "1000000"}, nil, "max peers"},
		{"idle timeout too short", []string{"--idle-timeout", "5s"}, nil, "idle timeout"},
		{"bad kubernetes mode", []string{"--kubernetes", "yes"}, nil, "invalid kubernetes mode"},
		{"empty cgroup root", []string{"--cgroup-root", ""}, nil, "cgroup root must not be empty"},
		{"empty ephemeral path", []string{"--ephemeral-range-path", ""}, nil, "must not be empty"},
		{"bad otlp protocol", []string{"--otlp-protocol", "http/json"}, nil, "invalid OTLP protocol"},
		{"otlp interval too short", []string{"--otlp-interval", "100ms"}, nil, "OTLP interval"},
		{"bad otlp headers", nil, map[string]string{"TCPLENS_OTLP_HEADERS": "token"}, "invalid --otlp-headers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.args, env(tt.env), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseHelp(t *testing.T) {
	var out strings.Builder
	_, err := Parse([]string{"--help"}, env(nil), &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"Usage: tcplens-agent", "TCPLENS_MAX_FLOWS", "-collect-interval"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("usage missing %q", want)
		}
	}
}

func TestEnvName(t *testing.T) {
	if got := EnvName("ephemeral-range-path"); got != "TCPLENS_EPHEMERAL_RANGE_PATH" {
		t.Errorf("EnvName = %q", got)
	}
}

func TestKubernetesEnabled(t *testing.T) {
	tests := []struct {
		mode, kubeconfig string
		inCluster, want  bool
	}{
		{"auto", "", false, false},
		{"auto", "", true, true},
		{"auto", "/root/.kube/config", false, true},
		{"true", "", false, true},
		{"false", "", true, false},
		{"false", "/root/.kube/config", true, false},
	}
	for _, tt := range tests {
		c := Config{Kubernetes: tt.mode, Kubeconfig: tt.kubeconfig}
		if got := c.KubernetesEnabled(tt.inCluster); got != tt.want {
			t.Errorf("%+v in cluster %v: got %v", c, tt.inCluster, got)
		}
	}
}

func TestParseXDP(t *testing.T) {
	cfg, err := Parse([]string{"--xdp-interfaces", " eth0, ens5 ,", "--xdp-rate-limit", "1000"},
		env(map[string]string{"TCPLENS_XDP_RULES": "/etc/tcplens/xdp/rules", "TCPLENS_XDP_DRY_RUN": "true"}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.XDPInterfaces) != 2 || cfg.XDPInterfaces[0] != "eth0" || cfg.XDPInterfaces[1] != "ens5" ||
		cfg.XDPRateLimit != 1000 || cfg.XDPRules != "/etc/tcplens/xdp/rules" || !cfg.XDPDryRun {
		t.Errorf("unexpected XDP config: %+v", cfg)
	}
}
