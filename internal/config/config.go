// Package config parses and validates the agent's configuration from flags and environment
// variables. Every flag --foo-bar can also be set with TCPLENS_FOO_BAR; flags win over the
// environment.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/mehdi124/tcplens/internal/bpf"
	"github.com/mehdi124/tcplens/internal/cgroup"
	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/otlp"
)

// EnvPrefix prefixes the environment variable of every flag.
const EnvPrefix = "TCPLENS_"

// Limits for validated values.
const (
	MinCollectInterval = 100 * time.Millisecond
	MinMaxFlows        = 1024
	MaxMaxFlows        = 1 << 22
	MaxRTTSampleRate   = 1 << 20
	MaxMaxPeers        = 100_000
	MinOTLPInterval    = time.Second
)

// Kubernetes modes.
const (
	KubernetesAuto = "auto"
	KubernetesOn   = "true"
	KubernetesOff  = "false"
)

// Config is the agent configuration.
type Config struct {
	ListenAddress      string
	MetricsPath        string
	CollectInterval    time.Duration
	MaxFlows           uint
	RTTSampleRate      uint
	MaxPeers           uint
	IdleTimeout        time.Duration
	AttachMode         bpf.AttachMode
	KernelBTF          string
	DNS                bool
	XDPInterfaces      []string
	XDPRules           string
	XDPRateLimit       uint64
	XDPDryRun          bool
	LogLevel           slog.Level
	EnablePprof        bool
	EphemeralRangePath string
	Kubernetes         string
	Kubeconfig         string
	CgroupRoot         string
	ShowVersion        bool

	// OTLP export; off unless OTLPEndpoint or OTEL_EXPORTER_OTLP_ENDPOINT is set.
	OTLPEndpoint string
	OTLPProtocol string
	OTLPInsecure bool
	OTLPHeaders  map[string]string
	OTLPInterval time.Duration
}

// Parse reads configuration from args and the environment (via getenv, usually os.Getenv).
// Usage and parse errors are written to output. It returns flag.ErrHelp for -h/--help.
func Parse(args []string, getenv func(string) string, output io.Writer) (Config, error) {
	var (
		cfg           Config
		logLevel      string
		attachMode    string
		xdpInterfaces string
		otlpHeaders   string
	)
	fs := flag.NewFlagSet("tcplens-agent", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&cfg.ListenAddress, "listen-address", ":9890", "address of the HTTP server for metrics and health checks")
	fs.StringVar(&cfg.MetricsPath, "metrics-path", "/metrics", "path where metrics are served")
	fs.DurationVar(&cfg.CollectInterval, "collect-interval", collector.DefaultInterval, "how often kernel maps are read")
	fs.UintVar(&cfg.MaxFlows, "max-flows", bpf.DefaultMaxFlows, "flows tracked per kernel map; the least recently used are evicted")
	fs.UintVar(&cfg.RTTSampleRate, "rtt-sample-rate", bpf.DefaultRTTSampleRate,
		"sample the RTT of one received TCP segment in N; 1 samples every segment, 0 disables RTT")
	fs.UintVar(&cfg.MaxPeers, "max-peers", collector.DefaultMaxPeers,
		"remote peers labeled per local pod or address; the rest are labeled \"other\". 0 means no limit")
	fs.DurationVar(&cfg.IdleTimeout, "idle-timeout", collector.DefaultIdleTimeout,
		"drop series and release peer slots after this long without traffic")
	fs.StringVar(&attachMode, "attach-mode", string(bpf.AttachAuto),
		"kernel hook type: auto (tp_btf, falling back to fentry, then raw_tp), tp_btf, fentry or raw_tp")
	fs.BoolVar(&cfg.DNS, "dns", false,
		"measure DNS request latency over UDP; reads the IP and UDP headers of every packet and the first 4 bytes of DNS messages")
	fs.StringVar(&xdpInterfaces, "xdp-interfaces", "",
		"attach the XDP packet filter to these interfaces (comma separated); empty disables it. It can drop packets")
	fs.StringVar(&cfg.XDPRules, "xdp-rules", "",
		"XDP rules file: one \"[block|allow] <address or prefix>\" per line, reloaded when it changes")
	fs.Uint64Var(&cfg.XDPRateLimit, "xdp-rate-limit", 0,
		"XDP: most packets per second accepted from one source address; sources with an allow rule are exempt. 0 disables")
	fs.BoolVar(&cfg.XDPDryRun, "xdp-dry-run", false, "XDP: count what would be dropped, but pass every packet")
	fs.StringVar(&cfg.KernelBTF, "kernel-btf", "",
		"BTF file of the running kernel, or a directory of <kernel release>.btf files, for kernels built without BTF (BTFHub)")
	fs.StringVar(&logLevel, "log-level", "info", "log level: debug, info, warn or error")
	fs.BoolVar(&cfg.EnablePprof, "enable-pprof", false, "serve Go profiling endpoints under /debug/pprof/")
	fs.StringVar(&cfg.EphemeralRangePath, "ephemeral-range-path", flow.EphemeralRangePath,
		"file with the local ephemeral port range, used to tell clients from servers")
	fs.StringVar(&cfg.Kubernetes, "kubernetes", KubernetesAuto,
		"label flows by pod and workload: auto (when running in a pod or with --kubeconfig), true or false")
	fs.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "kubeconfig file; empty uses the in-cluster service account")
	fs.StringVar(&cfg.CgroupRoot, "cgroup-root", cgroup.DefaultRoot,
		"mount point of the host cgroup v2 file system, used to find the pod of each socket")
	fs.StringVar(&cfg.OTLPEndpoint, "otlp-endpoint", "",
		"push metrics over OTLP to this collector (host:port or URL); empty uses OTEL_EXPORTER_OTLP_ENDPOINT, or disables export")
	fs.StringVar(&cfg.OTLPProtocol, "otlp-protocol", "",
		"OTLP protocol: grpc or http/protobuf; empty uses OTEL_EXPORTER_OTLP_PROTOCOL, or http/protobuf")
	fs.BoolVar(&cfg.OTLPInsecure, "otlp-insecure", false, "send OTLP without TLS to a host:port endpoint")
	fs.StringVar(&otlpHeaders, "otlp-headers", "", "headers sent with every OTLP export: key=value,key2=value2")
	fs.DurationVar(&cfg.OTLPInterval, "otlp-interval", otlp.DefaultInterval, "how often metrics are pushed over OTLP")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version information and exit")
	fs.Usage = func() {
		_, _ = fmt.Fprintf(output, "Usage: tcplens-agent [flags]\n\n"+
			"Every flag can also be set with an environment variable, e.g. --max-flows as %sMAX_FLOWS.\n\n", EnvPrefix)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if err := applyEnv(fs, getenv); err != nil {
		return Config{}, err
	}
	mode, err := bpf.ParseAttachMode(attachMode)
	if err != nil {
		return Config{}, err
	}
	cfg.AttachMode = mode
	for _, name := range strings.Split(xdpInterfaces, ",") {
		if name = strings.TrimSpace(name); name != "" {
			cfg.XDPInterfaces = append(cfg.XDPInterfaces, name)
		}
	}
	if cfg.OTLPHeaders, err = otlp.ParseHeaders(otlpHeaders); err != nil {
		return Config{}, fmt.Errorf("invalid --otlp-headers: %w", err)
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(logLevel)); err != nil {
		return Config{}, fmt.Errorf("invalid log level %q: want debug, info, warn or error", logLevel)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// EnvName returns the environment variable for a flag name, e.g. max-flows -> TCPLENS_MAX_FLOWS.
func EnvName(flagName string) string {
	return EnvPrefix + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

// applyEnv sets every flag not given on the command line from its environment variable.
func applyEnv(fs *flag.FlagSet, getenv func(string) string) error {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	var errs []error
	fs.VisitAll(func(f *flag.Flag) {
		if set[f.Name] || f.Name == "version" {
			return
		}
		name := EnvName(f.Name)
		if v, ok := lookup(getenv, name); ok {
			if err := fs.Set(f.Name, v); err != nil {
				errs = append(errs, fmt.Errorf("invalid %s=%q: %w", name, v, err))
			}
		}
	})
	return errors.Join(errs...)
}

func lookup(getenv func(string) string, name string) (string, bool) {
	v := strings.TrimSpace(getenv(name))
	return v, v != ""
}

// Validate checks that values are usable.
func (c Config) Validate() error {
	var errs []error
	if _, _, err := net.SplitHostPort(c.ListenAddress); err != nil {
		errs = append(errs, fmt.Errorf("invalid listen address %q: %w", c.ListenAddress, err))
	}
	switch {
	case !strings.HasPrefix(c.MetricsPath, "/"):
		errs = append(errs, fmt.Errorf("metrics path %q must start with /", c.MetricsPath))
	case c.MetricsPath == "/" || c.MetricsPath == "/healthz" || c.MetricsPath == "/readyz" ||
		strings.HasPrefix(c.MetricsPath, "/debug/"):
		errs = append(errs, fmt.Errorf("metrics path %q clashes with a built-in endpoint", c.MetricsPath))
	case strings.ContainsAny(c.MetricsPath, " {}"):
		errs = append(errs, fmt.Errorf("metrics path %q contains invalid characters", c.MetricsPath))
	}
	if c.CollectInterval < MinCollectInterval {
		errs = append(errs, fmt.Errorf("collect interval %s is below the minimum of %s", c.CollectInterval, MinCollectInterval))
	}
	if c.MaxFlows < MinMaxFlows || c.MaxFlows > MaxMaxFlows {
		errs = append(errs, fmt.Errorf("max flows %d must be between %d and %d", c.MaxFlows, MinMaxFlows, MaxMaxFlows))
	}
	switch {
	case len(c.XDPInterfaces) == 0 && (c.XDPRules != "" || c.XDPRateLimit > 0 || c.XDPDryRun):
		errs = append(errs, errors.New("--xdp-rules, --xdp-rate-limit and --xdp-dry-run need --xdp-interfaces"))
	case len(c.XDPInterfaces) > 0 && c.XDPRules == "" && c.XDPRateLimit == 0:
		errs = append(errs, errors.New("--xdp-interfaces needs --xdp-rules or --xdp-rate-limit"))
	}
	if c.MaxPeers > MaxMaxPeers {
		errs = append(errs, fmt.Errorf("max peers %d must be at most %d", c.MaxPeers, MaxMaxPeers))
	}
	if c.IdleTimeout < 2*c.CollectInterval {
		errs = append(errs, fmt.Errorf("idle timeout %s must be at least twice the collect interval %s", c.IdleTimeout, c.CollectInterval))
	}
	if c.RTTSampleRate > MaxRTTSampleRate {
		errs = append(errs, fmt.Errorf("rtt sample rate %d must be at most %d", c.RTTSampleRate, MaxRTTSampleRate))
	}
	switch c.Kubernetes {
	case KubernetesAuto, KubernetesOn, KubernetesOff:
	default:
		errs = append(errs, fmt.Errorf("invalid kubernetes mode %q: want auto, true or false", c.Kubernetes))
	}
	if c.CgroupRoot == "" {
		errs = append(errs, errors.New("cgroup root must not be empty"))
	}
	if c.EphemeralRangePath == "" {
		errs = append(errs, errors.New("ephemeral range path must not be empty"))
	}
	switch c.OTLPProtocol {
	case "", otlp.ProtocolGRPC, otlp.ProtocolHTTP:
	default:
		errs = append(errs, fmt.Errorf("invalid OTLP protocol %q: want %s or %s", c.OTLPProtocol, otlp.ProtocolGRPC, otlp.ProtocolHTTP))
	}
	if c.OTLPInterval < MinOTLPInterval {
		errs = append(errs, fmt.Errorf("OTLP interval %s is below the minimum of %s", c.OTLPInterval, MinOTLPInterval))
	}
	return errors.Join(errs...)
}

// KubernetesEnabled reports whether flows are labeled by pod: always with --kubernetes=true,
// never with false, and with auto when the agent runs in a pod or a kubeconfig is given.
func (c Config) KubernetesEnabled(inCluster bool) bool {
	switch c.Kubernetes {
	case KubernetesOn:
		return true
	case KubernetesOff:
		return false
	default:
		return inCluster || c.Kubeconfig != ""
	}
}

// FromOS parses os.Args and the process environment.
func FromOS(output io.Writer) (Config, error) {
	return Parse(os.Args[1:], os.Getenv, output)
}
