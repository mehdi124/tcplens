package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	restclient "k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"

	"github.com/mehdi124/tcplens/internal/top"
)

func init() { minInterval = time.Millisecond }

// counterScraper returns one agent whose retransmit counter grows by step on every scrape.
type counterScraper struct {
	mu    sync.Mutex
	calls int
	step  float64
	warn  error
}

func (c *counterScraper) Scrape(context.Context) ([]top.Scrape, []error, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	body := "# TYPE tcplens_tcp_retransmits_total counter\n" + fmt.Sprintf(
		`tcplens_tcp_retransmits_total{local_namespace="shop",local_pod="checkout-a",local_workload="checkout",remote_namespace="shop",remote_workload="payments",remote_kind="service",port="8080",role="client",state="ESTABLISHED"} %g`,
		c.step*float64(c.calls)) + "\n"
	var errs []error
	if c.warn != nil {
		errs = []error{c.warn}
	}
	return []top.Scrape{{Agent: "agent-a", Body: strings.NewReader(body)}}, errs, nil
}

func scraperOf(s scraper) func(topOptions) (scraper, error) {
	return func(topOptions) (scraper, error) { return s, nil }
}

func TestTopOnce(t *testing.T) {
	var out, errOut bytes.Buffer
	s := &counterScraper{step: 100, warn: errors.New("agent b: timeout")}
	if err := run(t.Context(), []string{"top", "--interval", "50ms"}, &out, &errOut, scraperOf(s)); err != nil {
		t.Fatal(err)
	}
	if s.calls != 2 {
		t.Errorf("scraped %d times, want 2", s.calls)
	}
	for _, want := range []string{"1 agents", "NAMESPACE", "WORKLOAD", "checkout", "payments (service)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
	if !strings.Contains(errOut.String(), "warning: agent b: timeout") {
		t.Errorf("stderr missing the scrape warning: %s", errOut.String())
	}
}

func TestTopNamespaceFilterAndNoActivity(t *testing.T) {
	var out bytes.Buffer
	s := &counterScraper{step: 1}
	if err := run(t.Context(), []string{"top", "--interval", "10ms", "-n", "other"}, &out, io.Discard, scraperOf(s)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No TCP activity") {
		t.Errorf("output = %s", out.String())
	}
}

func TestTopWatchStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := &counterScraper{step: 1}
	var out syncBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"top", "-w", "--interval", "10ms"}, &out, io.Discard, scraperOf(s)) }()
	deadline := time.Now().Add(5 * time.Second)
	for strings.Count(out.String(), "agents, rates") < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("run = %v, want context.Canceled", err)
	}
	if n := strings.Count(out.String(), "\033[H\033[2J"); n < 3 {
		t.Errorf("watch refreshed %d times", n)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRunErrors(t *testing.T) {
	never := func(topOptions) (scraper, error) { t.Fatal("scraper created"); return nil, nil }
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "missing command"},
		{[]string{"stats"}, `unknown command "stats"`},
		{[]string{"top", "--by", "node"}, "invalid --by"},
		{[]string{"top", "--sort", "bytes"}, "unknown sort column"},
		{[]string{"top", "--limit", "-1"}, "--limit"},
		{[]string{"top", "extra"}, "unexpected arguments"},
	} {
		err := run(t.Context(), tc.args, io.Discard, io.Discard, never)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("run(%v) = %v, want %q", tc.args, err, tc.want)
		}
	}
	minInterval = 5 * time.Second
	defer func() { minInterval = time.Millisecond }()
	if err := run(t.Context(), []string{"top", "--interval", "3s"}, io.Discard, io.Discard, never); err == nil {
		t.Error("accepted an interval below the minimum")
	}
	if err := run(t.Context(), []string{"top", "--help"}, io.Discard, io.Discard, never); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("--help = %v", err)
	}
}

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"version"}, &out, io.Discard, nil); err != nil || !strings.HasPrefix(out.String(), "tcplens ") {
		t.Errorf("version = %q, %v", out.String(), err)
	}
}

// proxyResponse is a canned pod proxy response.
type proxyResponse struct {
	body []byte
	err  error
}

func (r proxyResponse) DoRaw(context.Context) ([]byte, error) { return r.body, r.err }
func (r proxyResponse) Stream(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(r.body)), r.err
}

func agentPod(name string, port int32) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tcplens", Labels: map[string]string{"app.kubernetes.io/name": "tcplens"}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "agent"}}},
	}
	if port != 0 {
		p.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: "metrics", ContainerPort: port}}
	}
	return p
}

func TestKubeScraper(t *testing.T) {
	client := fake.NewClientset(agentPod("agent-a", 9999), agentPod("agent-b", 0),
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "tcplens"}})
	var mu sync.Mutex
	ports := map[string]string{}
	client.AddProxyReactor("pods", func(a clienttesting.Action) (bool, restclient.ResponseWrapper, error) {
		pa := a.(clienttesting.ProxyGetAction)
		mu.Lock()
		ports[pa.GetName()] = pa.GetPort()
		mu.Unlock()
		if pa.GetPath() != "metrics" || pa.GetScheme() != "http" {
			t.Errorf("proxy %s %s", pa.GetScheme(), pa.GetPath())
		}
		if pa.GetName() == "agent-b" {
			return true, proxyResponse{err: errors.New("connection refused")}, nil
		}
		return true, proxyResponse{body: []byte("# TYPE x counter\nx 1\n")}, nil
	})
	k := &kubeScraper{client: client, namespace: "tcplens", selector: "app.kubernetes.io/name=tcplens"}
	scrapes, errs, err := k.Scrape(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(scrapes) != 1 || scrapes[0].Agent != "agent-a" {
		t.Errorf("scrapes = %+v", scrapes)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "agent-b") {
		t.Errorf("errs = %v", errs)
	}
	if ports["agent-a"] != "9999" || ports["agent-b"] != "9890" || len(ports) != 2 {
		t.Errorf("proxied ports = %v (the unlabeled pod must not be scraped)", ports)
	}
}

func TestKubeScraperNoAgents(t *testing.T) {
	k := &kubeScraper{client: fake.NewClientset(), namespace: "monitoring", selector: "app.kubernetes.io/name=tcplens"}
	if _, _, err := k.Scrape(t.Context()); err == nil || !strings.Contains(err.Error(), "--agent-namespace") {
		t.Errorf("error = %v, want a hint about --agent-namespace", err)
	}
}
