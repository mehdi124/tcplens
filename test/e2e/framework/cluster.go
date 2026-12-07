// Package framework runs tcplens end-to-end tests against a kind cluster: it creates the
// cluster, loads images, installs the Helm chart, injects network faults and scrapes the agents.
// It drives the kind, docker, kubectl and helm command line tools, so a failing step can be
// repeated by hand with the command it logs.
package framework

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Config selects the cluster and images. FromEnv reads it from E2E_* environment variables.
type Config struct {
	// Cluster is the kind cluster name.
	Cluster string
	// NodeImage is the kind node image; empty uses kind's default.
	NodeImage string
	// Reuse uses an existing cluster of that name instead of creating one, and keeps it.
	Reuse bool
	// Keep leaves the cluster running after the tests, for debugging.
	Keep bool
	// AgentImage and WorkloadImage are loaded into the cluster from the local Docker daemon.
	AgentImage    string
	WorkloadImage string
	// Chart is the path of the Helm chart.
	Chart string
	// ArtifactsDir receives logs and scrapes when a test fails.
	ArtifactsDir string
}

// FromEnv returns the configuration from the environment, with defaults for a local run from
// the repository root's test/e2e directory.
func FromEnv(root string) Config {
	return Config{
		Cluster:       env("E2E_CLUSTER", "tcplens-e2e"),
		NodeImage:     os.Getenv("E2E_NODE_IMAGE"),
		Reuse:         os.Getenv("E2E_REUSE_CLUSTER") == "1",
		Keep:          os.Getenv("E2E_KEEP_CLUSTER") == "1",
		AgentImage:    env("E2E_AGENT_IMAGE", "ghcr.io/mehdi124/tcplens:e2e"),
		WorkloadImage: env("E2E_WORKLOAD_IMAGE", "tcplens-e2e-workload:dev"),
		Chart:         filepath.Join(root, "deploy", "helm", "tcplens"),
		ArtifactsDir:  env("E2E_ARTIFACTS", filepath.Join(root, "test", "e2e", "_artifacts")),
	}
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// Cluster is a running kind cluster with its own kubeconfig file; the user's kubeconfig is
// never touched.
type Cluster struct {
	Config
	Kubeconfig string
	created    bool
}

// Setup creates (or reuses) the cluster and loads the images into it.
func Setup(ctx context.Context, cfg Config, workdir string) (*Cluster, error) {
	c := &Cluster{Config: cfg, Kubeconfig: filepath.Join(workdir, "kubeconfig")}

	exists, err := c.exists(ctx)
	if err != nil {
		return nil, err
	}
	switch {
	case exists && !cfg.Reuse:
		return nil, fmt.Errorf("kind cluster %q exists; delete it or set E2E_REUSE_CLUSTER=1", cfg.Cluster)
	case exists:
		out, err := c.output(ctx, "kind", "get", "kubeconfig", "--name", cfg.Cluster)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(c.Kubeconfig, []byte(out), 0o600); err != nil {
			return nil, err
		}
	default:
		args := []string{"create", "cluster", "--name", cfg.Cluster, "--kubeconfig", c.Kubeconfig, "--wait", "3m"}
		if cfg.NodeImage != "" {
			args = append(args, "--image", cfg.NodeImage)
		}
		if err := c.Run(ctx, "kind", args...); err != nil {
			return nil, err
		}
		c.created = true
	}

	for _, img := range []string{cfg.AgentImage, cfg.WorkloadImage} {
		if err := c.Run(ctx, "kind", "load", "docker-image", "--name", cfg.Cluster, img); err != nil {
			return nil, fmt.Errorf("load %s (build it first, see `make e2e`): %w", img, err)
		}
	}
	return c, nil
}

// Teardown deletes the cluster unless it was reused or Keep is set.
func (c *Cluster) Teardown(ctx context.Context) error {
	if !c.created || c.Keep {
		log.Printf("leaving kind cluster %q running: rerun with E2E_REUSE_CLUSTER=1, inspect it after "+
			"`kind export kubeconfig --name %[1]s`, delete it with `kind delete cluster --name %[1]s`", c.Cluster)
		return nil
	}
	return c.Run(ctx, "kind", "delete", "cluster", "--name", c.Cluster)
}

func (c *Cluster) exists(ctx context.Context) (bool, error) {
	out, err := c.output(ctx, "kind", "get", "clusters")
	if err != nil {
		return false, err
	}
	for _, name := range strings.Fields(out) {
		if name == c.Cluster {
			return true, nil
		}
	}
	return false, nil
}

// InstallChart installs or upgrades the tcplens chart with the agent image and extra --set
// values, and waits for the DaemonSet to be ready.
func (c *Cluster) InstallChart(ctx context.Context, set ...string) error {
	i := strings.LastIndex(c.AgentImage, ":")
	repo, tag := c.AgentImage[:max(i, 0)], c.AgentImage[i+1:]
	if i < 0 || strings.Contains(tag, "/") {
		return fmt.Errorf("agent image %q needs a tag", c.AgentImage)
	}
	args := []string{
		"upgrade", "--install", "tcplens", c.Chart,
		"--namespace", AgentNamespace, "--create-namespace",
		"--set", "image.repository=" + repo,
		"--set", "image.tag=" + tag,
		"--set", "image.pullPolicy=Never",
		"--wait", "--timeout", "3m",
	}
	for _, s := range set {
		args = append(args, "--set", s)
	}
	return c.Run(ctx, "helm", args...)
}

// Apply applies a manifest given on stdin.
func (c *Cluster) Apply(ctx context.Context, manifest string) error {
	return c.run(ctx, strings.NewReader(manifest), "kubectl", "apply", "-f", "-")
}

// Kubectl runs kubectl and returns its standard output.
func (c *Cluster) Kubectl(ctx context.Context, args ...string) (string, error) {
	return c.output(ctx, "kubectl", args...)
}

// Run runs a command with the cluster's kubeconfig, logging the command and its output.
func (c *Cluster) Run(ctx context.Context, name string, args ...string) error {
	return c.run(ctx, nil, name, args...)
}

func (c *Cluster) run(ctx context.Context, stdin *strings.Reader, name string, args ...string) error {
	log.Printf("$ %s %s", name, strings.Join(args, " "))
	cmd := c.command(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		log.Print(strings.TrimRight(string(out), "\n"))
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func (c *Cluster) output(ctx context.Context, name string, args ...string) (string, error) {
	var stderr bytes.Buffer
	cmd := c.command(ctx, name, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (c *Cluster) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // test tooling runs fixed tools
	cmd.Env = append(os.Environ(), "KUBECONFIG="+c.Kubeconfig)
	return cmd
}

// Eventually calls check until it returns nil or timeout passes, and returns the last error.
func Eventually(ctx context.Context, timeout, every time.Duration, check func() error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		err := check()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("after %s: %w", timeout, err)
		case <-time.After(every):
		}
	}
}

// ErrNoAgents is returned when no agent pod is running.
var ErrNoAgents = errors.New("no tcplens agent pods")
