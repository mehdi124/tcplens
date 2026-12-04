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

	"github.com/mehdi124/tcplens/internal/bpf"
	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/config"
	"github.com/mehdi124/tcplens/internal/flow"
	"github.com/mehdi124/tcplens/internal/metrics"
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
	})
	if err != nil {
		return fmt.Errorf("load eBPF programs: %w", err)
	}
	defer func() {
		if cerr := progs.Close(); cerr != nil {
			logger.Warn("closing eBPF programs", "error", cerr)
		}
	}()

	m := metrics.New(info, kernel)
	attached := progs.Info()
	exported := make([]metrics.Program, 0, len(attached))
	for _, p := range attached {
		exported = append(exported, metrics.Program{Name: p.Program, Hook: p.Hook, AttachType: p.AttachType})
		logger.Info("attached eBPF program", "program", p.Program, "hook", p.Hook, "attach_type", p.AttachType)
	}
	m.SetPrograms(exported)
	for _, f := range progs.Failures() {
		logger.Warn("eBPF feature disabled: it could not be loaded on this kernel",
			"feature", f.Feature, "error", f.Err)
	}

	coll := collector.New(progs, m, collector.Config{Interval: cfg.CollectInterval, Ports: ports, Logger: logger})
	srv := server.New(server.Config{
		Addr:        cfg.ListenAddress,
		MetricsPath: cfg.MetricsPath,
		Metrics:     m.Handler(),
		Ready:       coll.Ready,
		EnablePprof: cfg.EnablePprof,
	})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { coll.Run(ctx) })

	logger.Info("serving metrics", "address", cfg.ListenAddress, "path", cfg.MetricsPath,
		"ephemeral_ports", fmt.Sprintf("%d-%d", ports.Low, ports.High),
		"collect_interval", cfg.CollectInterval.String())
	err = srv.Run(ctx) // returns on ctx cancel (nil) or on a server failure
	cancel()
	wg.Wait()
	logger.Info("shutting down")
	return err
}
