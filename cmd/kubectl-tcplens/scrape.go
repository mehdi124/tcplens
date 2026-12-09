package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/mehdi124/tcplens/internal/top"
)

// defaultMetricsPort is used when an agent pod has no container port named "metrics".
const defaultMetricsPort = 9890

// scraper reads /metrics of every running agent.
type scraper interface {
	// Scrape returns the metrics of the agents it could read and an error per agent it could
	// not. It fails only if no agent is found.
	Scrape(ctx context.Context) ([]top.Scrape, []error, error)
}

// kubeScraper reads agents through the API server's pod proxy, so it needs no port-forward and
// no Prometheus, only `get` on pods and pods/proxy in the agent namespace.
type kubeScraper struct {
	client    kubernetes.Interface
	namespace string
	selector  string
}

func newKubeScraper(kubeconfig, kubeContext, namespace, selector string) (*kubeScraper, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules,
		&clientcmd.ConfigOverrides{CurrentContext: kubeContext}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig: %w", err)
	}
	cfg.UserAgent = "kubectl-tcplens"
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &kubeScraper{client: client, namespace: namespace, selector: selector}, nil
}

func (k *kubeScraper) Scrape(ctx context.Context) ([]top.Scrape, []error, error) {
	pods, err := k.client.CoreV1().Pods(k.namespace).List(ctx, metav1.ListOptions{
		LabelSelector: k.selector, FieldSelector: "status.phase=Running",
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list agent pods in namespace %s: %w", k.namespace, err)
	}
	if len(pods.Items) == 0 {
		return nil, nil, fmt.Errorf("no running tcplens agents in namespace %q with labels %q "+
			"(set --agent-namespace if tcplens is installed elsewhere)", k.namespace, k.selector)
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		scrapes []top.Scrape
		errs    []error
	)
	for _, pod := range pods.Items {
		wg.Go(func() {
			body, err := k.client.CoreV1().Pods(k.namespace).
				ProxyGet("http", pod.Name, strconv.Itoa(metricsPort(pod)), "metrics", nil).DoRaw(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("agent %s: %w", pod.Name, err))
				return
			}
			scrapes = append(scrapes, top.Scrape{Agent: pod.Name, Body: bytes.NewReader(body)})
		})
	}
	wg.Wait()
	if len(scrapes) == 0 {
		return nil, errs, errors.Join(append([]error{errors.New("no agent could be read")}, errs...)...)
	}
	return scrapes, errs, nil
}

// metricsPort returns the agent's container port named "metrics".
func metricsPort(pod corev1.Pod) int {
	for _, c := range pod.Spec.Containers {
		for _, p := range c.Ports {
			if p.Name == "metrics" {
				return int(p.ContainerPort)
			}
		}
	}
	return defaultMetricsPort
}
