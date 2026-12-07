//go:build e2e

// Package e2e tests tcplens end to end: the Helm chart on a kind cluster, real traffic between
// pods, injected packet loss and delay, and the metrics the agents export. Run it with
// `make e2e`; see test/e2e/README.md.
package e2e

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mehdi124/tcplens/test/e2e/framework"
)

// Faults injected on traffic sent to the client pod: the server's bulk transfers lose segments
// and every round trip between them takes at least injectedDelay.
const (
	injectedDelay = 20 * time.Millisecond
	netemOptions  = "delay 20ms loss 5%"
)

// collectInterval is short so that metrics show up quickly.
const collectInterval = "2s"

var cluster *framework.Cluster

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	log.SetFlags(log.Ltime)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		log.Print(err)
		return 1
	}
	workdir, err := os.MkdirTemp("", "tcplens-e2e-")
	if err != nil {
		log.Print(err)
		return 1
	}
	defer func() { _ = os.RemoveAll(workdir) }()

	cluster, err = framework.Setup(ctx, framework.FromEnv(root), workdir)
	if err != nil {
		log.Printf("setup: %v", err)
		return 1
	}
	defer func() {
		if err := cluster.Teardown(context.WithoutCancel(ctx)); err != nil {
			log.Printf("teardown: %v", err)
		}
	}()

	if err := deploy(ctx); err != nil {
		log.Printf("setup: %v", err)
		log.Printf("diagnostics saved in %s", cluster.CollectArtifacts(ctx, "setup"))
		return 1
	}

	code := m.Run()
	if code != 0 {
		log.Printf("diagnostics saved in %s", cluster.CollectArtifacts(ctx, "tests"))
	}
	return code
}

func deploy(ctx context.Context) error {
	if err := cluster.InstallChart(ctx, "agent.collectInterval="+collectInterval); err != nil {
		return err
	}
	if err := cluster.DeployWorkloads(ctx); err != nil {
		return err
	}
	pod, node, err := cluster.PodOf(ctx, framework.WorkloadNamespace, "app="+framework.ClientWorkload)
	if err != nil {
		return err
	}
	return cluster.Netem(ctx, framework.WorkloadNamespace, pod, node, netemOptions)
}

// eventually scrapes the agents until check passes, failing the test after timeout.
func eventually(t *testing.T, timeout time.Duration, check func(framework.Metrics) error) {
	t.Helper()
	err := framework.Eventually(t.Context(), timeout, 3*time.Second, func() error {
		ms, err := cluster.Scrape(t.Context())
		if err != nil {
			return err
		}
		return check(ms)
	})
	if err != nil {
		t.Fatal(err)
	}
}
