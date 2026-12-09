// Command kubectl-tcplens is a kubectl plugin for tcplens. Installed on the PATH it runs as
// `kubectl tcplens`.
//
//	kubectl tcplens top     live TCP health per workload and peer, read from the agents
//	kubectl tcplens version print the plugin version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mehdi124/tcplens/internal/top"
	"github.com/mehdi124/tcplens/internal/version"
)

const usage = `kubectl tcplens shows what the tcplens agents in a cluster measure.

Usage:
  kubectl tcplens top [flags]   live TCP health per workload and peer
  kubectl tcplens version       print the plugin version

Run "kubectl tcplens top --help" for the flags of top.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	newScraper := func(o topOptions) (scraper, error) {
		return newKubeScraper(o.kubeconfig, o.context, o.agentNamespace, o.selector)
	}
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, newScraper)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, context.Canceled):
	default:
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// minInterval is the shortest --interval: agents read the kernel every 5 seconds by default,
// so two scrapes less than that apart can both fall between two reads and show nothing. Tests
// lower it.
var minInterval = 5 * time.Second

type topOptions struct {
	kubeconfig, context      string
	agentNamespace, selector string
	namespace                string
	interval                 time.Duration
	watch                    bool
	by                       string
	sort                     string
	limit                    int
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, newScraper func(topOptions) (scraper, error)) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return errors.New("missing command")
	}
	switch args[0] {
	case "top":
		return runTop(ctx, args[1:], stdout, stderr, newScraper)
	case "version", "--version":
		_, err := fmt.Fprintln(stdout, version.Get())
		return err
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return nil
	default:
		_, _ = fmt.Fprint(stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func parseTop(args []string, stderr io.Writer) (topOptions, error) {
	var o topOptions
	fs := flag.NewFlagSet("kubectl tcplens top", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "kubeconfig file; default: $KUBECONFIG or ~/.kube/config")
	fs.StringVar(&o.context, "context", "", "kubeconfig context; default: the current context")
	fs.StringVar(&o.namespace, "namespace", "", "only show pods of this namespace; default: all")
	fs.StringVar(&o.namespace, "n", "", "shorthand for --namespace")
	fs.StringVar(&o.agentNamespace, "agent-namespace", "tcplens", "namespace the tcplens agents run in")
	fs.StringVar(&o.selector, "selector", "app.kubernetes.io/name=tcplens", "label selector of the agent pods")
	fs.DurationVar(&o.interval, "interval", 10*time.Second, "time between the two scrapes a rate is computed from")
	fs.BoolVar(&o.watch, "watch", false, "refresh every interval until interrupted")
	fs.BoolVar(&o.watch, "w", false, "shorthand for --watch")
	fs.StringVar(&o.by, "by", string(top.ByWorkload), "local side of each row: workload or pod")
	fs.StringVar(&o.sort, "sort", "retransmits", "sort column, highest first: "+fmt.Sprint(top.SortColumns()))
	fs.IntVar(&o.limit, "limit", 20, "rows to show; 0 shows all")
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, "Usage: kubectl tcplens top [flags]\n\n"+
			"Scrapes every tcplens agent twice, --interval apart, through the API server's pod\n"+
			"proxy, and prints per-second rates per local workload (or pod) and peer.\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	switch top.GroupBy(o.by) {
	case top.ByWorkload, top.ByPod:
	default:
		return o, fmt.Errorf("invalid --by %q: want workload or pod", o.by)
	}
	if err := top.Sort(nil, o.sort); err != nil {
		return o, err
	}
	if o.interval < minInterval {
		return o, fmt.Errorf("--interval %s is too short: agents update their metrics every 5 seconds, use at least %s",
			o.interval, minInterval)
	}
	if o.limit < 0 {
		return o, errors.New("--limit must not be negative")
	}
	return o, nil
}

func runTop(ctx context.Context, args []string, stdout, stderr io.Writer, newScraper func(topOptions) (scraper, error)) error {
	o, err := parseTop(args, stderr)
	if err != nil {
		return err
	}
	s, err := newScraper(o)
	if err != nil {
		return err
	}
	by := top.GroupBy(o.by)

	snapshot := func() (top.Snapshot, int, error) {
		at := time.Now()
		scrapes, errs, err := s.Scrape(ctx)
		if err != nil {
			return top.Snapshot{}, 0, err
		}
		for _, e := range errs {
			_, _ = fmt.Fprintln(stderr, "warning:", e)
		}
		snap, err := top.Parse(at, by, scrapes...)
		return snap, len(scrapes), err
	}

	prev, _, err := snapshot()
	if err != nil {
		return err
	}
	if !o.watch {
		_, _ = fmt.Fprintf(stderr, "measuring for %s...\n", o.interval)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(o.interval):
		}
		cur, agents, err := snapshot()
		if err != nil {
			return err
		}
		rows, err := top.Rates(prev, cur)
		if err != nil {
			return err
		}
		rows = top.Filter(rows, o.namespace)
		if err := top.Sort(rows, o.sort); err != nil {
			return err
		}
		if o.watch {
			_, _ = fmt.Fprint(stdout, "\033[H\033[2J") // clear the terminal
		}
		_, _ = fmt.Fprintf(stdout, "%d agents, rates over %s, %s\n\n", agents,
			cur.At.Sub(prev.At).Round(100*time.Millisecond), cur.At.Format(time.TimeOnly))
		if len(rows) == 0 {
			_, _ = fmt.Fprintln(stdout, "No TCP activity measured in this interval. Agents started with a "+
				"--collect-interval longer than --interval need a longer --interval.")
		} else if err := top.Write(stdout, rows, by, o.limit); err != nil {
			return err
		}
		if !o.watch {
			return nil
		}
		prev = cur
	}
}
