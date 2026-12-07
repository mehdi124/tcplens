package framework

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AgentNamespace is where the chart is installed.
const AgentNamespace = "tcplens"

const agentSelector = "app.kubernetes.io/name=tcplens"

// AgentPods returns the names of the running agent pods.
func (c *Cluster) AgentPods(ctx context.Context) ([]string, error) {
	out, err := c.Kubectl(ctx, "-n", AgentNamespace, "get", "pods", "-l", agentSelector,
		"--field-selector=status.phase=Running", "-o", "jsonpath={.items[*].metadata.name}")
	if err != nil {
		return nil, err
	}
	pods := strings.Fields(out)
	if len(pods) == 0 {
		return nil, ErrNoAgents
	}
	return pods, nil
}

// Scrape reads /metrics of every agent through the API server proxy and returns all samples.
func (c *Cluster) Scrape(ctx context.Context) (Metrics, error) {
	pods, err := c.AgentPods(ctx)
	if err != nil {
		return nil, err
	}
	var all Metrics
	for _, pod := range pods {
		raw, err := c.Kubectl(ctx, "get", "--raw",
			fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:9890/proxy/metrics", AgentNamespace, pod))
		if err != nil {
			return nil, err
		}
		ms, err := ParseMetrics(strings.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("parse metrics of %s: %w", pod, err)
		}
		all = append(all, ms...)
	}
	return all, nil
}

// PodOf returns the name and node of the first running pod matching selector in namespace.
func (c *Cluster) PodOf(ctx context.Context, namespace, selector string) (pod, node string, err error) {
	out, err := c.Kubectl(ctx, "-n", namespace, "get", "pods", "-l", selector,
		"--field-selector=status.phase=Running",
		"-o", "jsonpath={.items[0].metadata.name} {.items[0].spec.nodeName}")
	if err != nil {
		return "", "", err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return "", "", fmt.Errorf("no running pod matches %s in %s", selector, namespace)
	}
	return f[0], f[1], nil
}

// Netem adds a netem qdisc with the given options (for example "delay 20ms loss 5%") to the
// host side of the pod's veth. It shapes traffic sent to the pod. The workload image's iflink
// command finds the interface; kind nodes are Docker containers named after the node.
func (c *Cluster) Netem(ctx context.Context, namespace, pod, node, options string) error {
	idx, err := c.Kubectl(ctx, "-n", namespace, "exec", pod, "--", "/workload", "iflink")
	if err != nil {
		return err
	}
	idx = strings.TrimSpace(idx)
	links, err := c.output(ctx, "docker", "exec", node, "ip", "-o", "link")
	if err != nil {
		return err
	}
	var veth string
	for line := range strings.Lines(links) {
		if n, rest, ok := strings.Cut(line, ": "); ok && n == idx {
			veth, _, _ = strings.Cut(rest, "@")
			veth, _, _ = strings.Cut(veth, ":")
			break
		}
	}
	if veth == "" {
		return fmt.Errorf("no interface with index %s on node %s", idx, node)
	}
	args := append([]string{"exec", node, "tc", "qdisc", "replace", "dev", veth, "root", "netem"},
		strings.Fields(options)...)
	return c.Run(ctx, "docker", args...)
}

// CollectArtifacts saves agent logs, pod state and a scrape under ArtifactsDir/name, for
// debugging a failed run.
func (c *Cluster) CollectArtifacts(ctx context.Context, name string) string {
	dir := filepath.Join(c.ArtifactsDir, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return ""
	}
	save := func(file string, args ...string) {
		out, err := c.Kubectl(ctx, args...)
		if err != nil {
			out += "\n" + err.Error()
		}
		_ = os.WriteFile(filepath.Join(dir, file), []byte(out), 0o600)
	}
	save("pods.txt", "get", "pods", "-A", "-o", "wide")
	save("events.txt", "get", "events", "-A", "--sort-by=.lastTimestamp")
	save("agent.log", "-n", AgentNamespace, "logs", "-l", agentSelector, "--tail=-1", "--prefix")
	save("workloads.log", "-n", WorkloadNamespace, "logs", "-l", "e2e=tcplens", "--tail=200", "--prefix")
	if pods, err := c.AgentPods(ctx); err == nil {
		for _, pod := range pods {
			save(pod+".metrics", "get", "--raw",
				fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:9890/proxy/metrics", AgentNamespace, pod))
		}
	}
	return dir
}
