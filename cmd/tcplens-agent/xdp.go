package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/mehdi124/tcplens/internal/bpf"
	"github.com/mehdi124/tcplens/internal/config"
	"github.com/mehdi124/tcplens/internal/metrics"
	"github.com/mehdi124/tcplens/internal/xdprules"
)

// xdpFilter is the attached XDP packet filter.
type xdpFilter interface {
	SetRules([]xdprules.Rule) error
	Rules() int
	Counts() ([]bpf.XDPCount, error)
	Close() error
}

// loadXDP attaches the XDP filter. Tests replace it.
var loadXDP = func(opts bpf.XDPOptions) (xdpFilter, error) {
	x, err := bpf.LoadXDP(opts)
	if err != nil {
		return nil, err
	}
	return x, nil
}

// xdpReloadInterval is how often the rules file is checked for changes. A mounted ConfigMap
// changes within about a minute of an update.
var xdpReloadInterval = 10 * time.Second

// startXDP attaches the XDP filter with the rules of --xdp-rules and reloads them when the
// file changes. The returned function stops the reloads and detaches the filter.
func startXDP(cfg config.Config, m *metrics.Metrics, logger *slog.Logger) (func(), error) {
	var (
		rules   []xdprules.Rule
		content []byte
		err     error
	)
	if cfg.XDPRules != "" {
		if content, err = os.ReadFile(cfg.XDPRules); err != nil {
			return nil, fmt.Errorf("read XDP rules: %w", err)
		}
		if rules, err = xdprules.Parse(bytes.NewReader(content)); err != nil {
			return nil, fmt.Errorf("XDP rules %s: %w", cfg.XDPRules, err)
		}
	}
	x, err := loadXDP(bpf.XDPOptions{Interfaces: cfg.XDPInterfaces, RateLimit: cfg.XDPRateLimit, DryRun: cfg.XDPDryRun})
	if err != nil {
		return nil, fmt.Errorf("attach XDP filter: %w", err)
	}
	if err := x.SetRules(rules); err != nil {
		_ = x.Close()
		return nil, fmt.Errorf("load XDP rules: %w", err)
	}
	m.EnableXDP(xdpStatus{x}, cfg.XDPDryRun)
	logger.Info("XDP filter attached", "interfaces", cfg.XDPInterfaces, "rules", len(rules),
		"rate_limit", cfg.XDPRateLimit, "dry_run", cfg.XDPDryRun)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if cfg.XDPRules != "" {
			watchXDPRules(ctx, cfg.XDPRules, content, x, logger)
		}
	}()
	return func() {
		cancel()
		<-done
		if err := x.Close(); err != nil {
			logger.Warn("detaching XDP filter", "error", err)
		}
	}, nil
}

// watchXDPRules reloads the rules whenever the file's content changes. A file that cannot be
// read or parsed leaves the current rules in place.
func watchXDPRules(ctx context.Context, path string, last []byte, x xdpFilter, logger *slog.Logger) {
	ticker := time.NewTicker(xdpReloadInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		content, err := os.ReadFile(path) //nolint:gosec // operator-configured --xdp-rules file
		if err != nil {
			logger.Warn("reading XDP rules; keeping the current ones", "path", path, "error", err)
			continue
		}
		if bytes.Equal(content, last) {
			continue
		}
		rules, err := xdprules.Parse(bytes.NewReader(content))
		if err == nil {
			err = x.SetRules(rules)
		}
		if err != nil {
			logger.Warn("invalid XDP rules; keeping the current ones", "path", path, "error", err)
			last = content // warn once per change
			continue
		}
		last = content
		logger.Info("reloaded XDP rules", "path", path, "rules", len(rules))
	}
}

// xdpStatus adapts the filter to metrics.XDPStatus.
type xdpStatus struct{ x xdpFilter }

func (s xdpStatus) Rules() int { return s.x.Rules() }

func (s xdpStatus) Counts() ([]metrics.XDPCount, error) {
	counts, err := s.x.Counts()
	if err != nil {
		return nil, err
	}
	out := make([]metrics.XDPCount, len(counts))
	for i, c := range counts {
		out[i] = metrics.XDPCount{Interface: c.Interface, Verdict: c.Verdict, Packets: c.Packets}
	}
	return out, nil
}
