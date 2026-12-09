// Command tcplens-agent runs on every node and exports TCP metrics collected with eBPF.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/mehdi124/tcplens/internal/bpf"
	"github.com/mehdi124/tcplens/internal/cgroup"
	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/config"
	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/kube"
	"github.com/mehdi124/tcplens/internal/metrics"
	"github.com/mehdi124/tcplens/internal/otlp"
	"github.com/mehdi124/tcplens/internal/server"
	"github.com/mehdi124/tcplens/internal/version"
)

// programs is what the agent needs from loaded eBPF programs.
type programs interface {
	collector.Source
	Info() []bpf.ProgramInfo
	Failures() []bpf.FeatureError
	Close() error
}

// loader loads and attaches the eBPF programs. Tests replace it.
type loader func(bpf.Options) (programs, error)

func loadBPF(opts bpf.Options) (programs, error) {
	p, err := bpf.Load(opts)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// newKubeClient creates the Kubernetes client. Tests replace it.
var newKubeClient = kube.NewClient

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr, loadBPF)
	stop()

	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return
	default:
		fmt.Fprintln(os.Stderr, "tcplens-agent:", err)
		os.Exit(1)
	}
}

// run parses the configuration and runs the agent until ctx is canceled or the HTTP server fails.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, load loader) error {
	cfg, err := config.Parse(args, getenv, stderr)
	if err != nil {
		return err
	}
	if cfg.ShowVersion {
		_, err := fmt.Fprintln(stdout, version.Get())
		return err
	}

	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	info := version.Get()
	kernel := version.KernelRelease()
	logger.Info("starting tcplens-agent",
		"version", info.Version, "commit", info.Commit, "platform", info.Platform, "kernel", kernel)

	ports, err := flow.LoadEphemeralRange(cfg.EphemeralRangePath)
	if err != nil {
		return fmt.Errorf("read ephemeral port range: %w", err)
	}

	progs, err := load(bpf.Options{
		MaxFlows:      uint32(cfg.MaxFlows),
		RTTSampleRate: uint32(cfg.RTTSampleRate),
		AttachMode:    cfg.AttachMode,
		KernelBTF:     cfg.KernelBTF,
		DNS:           cfg.DNS,
	})
	if err != nil {
		return fmt.Errorf("load eBPF programs: %w", err)
	}
	defer func() {
		if cerr := progs.Close(); cerr != nil {
			logger.Warn("closing eBPF programs", "error", cerr)
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	schema, resolver := metrics.Standalone, collector.Resolver(collector.AddrResolver{})
	var waitForKube func(context.Context) error
	if cfg.KubernetesEnabled(kube.InCluster(getenv)) {
		meta, err := startKube(ctx, cfg, info.Version)
		if err != nil {
			return err
		}
		defer meta.Shutdown() // after cancel: waits for the watches to stop
		var cgroups kube.Cgroups
		if cg, err := cgroup.New(cfg.CgroupRoot, cgroup.DefaultMinRescan); err != nil {
			logger.Warn("pods on the host network cannot be identified: no cgroup v2 file system",
				"cgroup_root", cfg.CgroupRoot, "error", err)
		} else {
			cgroups = cg
			logger.Info("found cgroups", "cgroup_root", cfg.CgroupRoot, "cgroups", cg.Len())
		}
		schema, resolver, waitForKube = metrics.Kubernetes, kube.NewResolver(meta, cgroups), meta.WaitForSync
	}
	logger.Info("labeling flows", "mode", schema.Name(), "max_peers", cfg.MaxPeers, "idle_timeout", cfg.IdleTimeout.String())

	m := metrics.New(info, kernel, schema)
	if len(cfg.XDPInterfaces) > 0 {
		stopXDP, err := startXDP(cfg, m, logger)
		if err != nil {
			return err
		}
		defer stopXDP()
	}
	if stop, err := startOTLP(ctx, cfg, getenv, info.Version, m, logger); err != nil {
		return err
	} else if stop != nil {
		defer stop()
	}
	attached := progs.Info()
	exported := make([]metrics.Program, 0, len(attached))
	for _, p := range attached {
		exported = append(exported, metrics.Program{Name: p.Program, Hook: p.Hook, AttachType: p.AttachType})
		logger.Info("attached eBPF program", "program", p.Program, "hook", p.Hook, "attach_type", p.AttachType)
	}
	m.SetPrograms(exported)
	if cfg.KernelBTF != "" {
		logger.Info("relocated eBPF programs against a kernel BTF file", "kernel_btf", cfg.KernelBTF)
	}
	for _, f := range progs.Failures() {
		logger.Warn("eBPF feature disabled: it could not be loaded on this kernel",
			"feature", f.Feature, "error", f.Err)
	}

	coll := collector.New(progs, m, collector.Config{
		Interval:    cfg.CollectInterval,
		Ports:       ports,
		Resolver:    resolver,
		MaxPeers:    int(cfg.MaxPeers),
		IdleTimeout: cfg.IdleTimeout,
		DropReason:  bpf.DropReasons(),
		Logger:      logger,
	})
	srv := server.New(server.Config{
		Addr:        cfg.ListenAddress,
		MetricsPath: cfg.MetricsPath,
		Metrics:     m.Handler(),
		Ready:       coll.Ready,
		EnablePprof: cfg.EnablePprof,
	})

	var wg sync.WaitGroup
	wg.Go(func() {
		// Kernel values are cumulative, so nothing is lost while waiting: the first collection
		// after the sync reports everything since the programs were attached, with labels.
		if waitForKube != nil {
			if err := waitForKube(ctx); err != nil {
				if ctx.Err() == nil {
					logger.Error("Kubernetes metadata did not sync", "error", err)
				}
				return
			}
			logger.Info("Kubernetes metadata synced")
		}
		coll.Run(ctx)
	})

	logger.Info("serving metrics", "address", cfg.ListenAddress, "path", cfg.MetricsPath,
		"ephemeral_ports", fmt.Sprintf("%d-%d", ports.Low, ports.High),
		"collect_interval", cfg.CollectInterval.String())
	err = srv.Run(ctx) // returns on ctx cancel (nil) or on a server failure
	cancel()
	wg.Wait()
	logger.Info("shutting down")
	return err
}

// startOTLP starts pushing metrics over OTLP if it is configured. The returned function pushes
// the last values and stops; it is nil when export is off.
func startOTLP(ctx context.Context, cfg config.Config, getenv func(string) string, agentVersion string,
	m *metrics.Metrics, logger *slog.Logger,
) (func(), error) {
	oc := otlp.Config{
		Endpoint:       cfg.OTLPEndpoint,
		Protocol:       cfg.OTLPProtocol,
		Insecure:       cfg.OTLPInsecure,
		Headers:        cfg.OTLPHeaders,
		Interval:       cfg.OTLPInterval,
		ServiceVersion: agentVersion,
		// The chart sets NODE_NAME from the pod's spec.nodeName.
		Attributes: map[string]string{"k8s.node.name": getenv("NODE_NAME")},
		Getenv:     getenv,
		Logger:     logger,
	}
	if !oc.Enabled() {
		return nil, nil
	}
	protocol, err := oc.ResolvedProtocol()
	if err != nil {
		return nil, err
	}
	exp, err := otlp.Start(ctx, oc, m.Registry())
	if err != nil {
		return nil, fmt.Errorf("start OTLP export: %w", err)
	}
	logger.Info("pushing metrics over OTLP", "protocol", protocol, "interval", cfg.OTLPInterval.String())
	return func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := exp.Shutdown(sctx); err != nil {
			logger.Warn("final OTLP export failed", "error", err)
		}
	}, nil
}

// startKube connects to the API server and starts watching pods, Services and nodes.
func startKube(ctx context.Context, cfg config.Config, agentVersion string) (*kube.Cache, error) {
	client, err := newKubeClient(cfg.Kubeconfig, "tcplens-agent/"+agentVersion)
	if err != nil {
		return nil, fmt.Errorf("connect to Kubernetes (use --kubernetes=false outside a cluster): %w", err)
	}
	meta, err := kube.NewCache(client, 0)
	if err != nil {
		return nil, err
	}
	meta.Start(ctx)
	return meta, nil
}
