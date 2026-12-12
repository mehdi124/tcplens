//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mehdi124/tcplens/test/e2e/framework"
)

const waitMetrics = 2 * time.Minute

// Label sets of the two directions between the e2e workloads. The client reaches the server
// through its Service (kube-proxy keeps the cluster IP as the socket's peer); the server sees
// the client's Deployment.
func clientToServer(port string) map[string]string {
	return map[string]string{
		"local_namespace": framework.WorkloadNamespace, "local_workload": framework.ClientWorkload,
		"remote_namespace": framework.WorkloadNamespace, "remote_workload": framework.ServerWorkload,
		"remote_kind": "service", "port": port,
	}
}

func serverToClient(port string) map[string]string {
	return map[string]string{
		"local_namespace": framework.WorkloadNamespace, "local_workload": framework.ServerWorkload,
		"remote_namespace": framework.WorkloadNamespace, "remote_workload": framework.ClientWorkload,
		"remote_kind": "deployment", "port": port,
	}
}

func with(labels map[string]string, kv ...string) map[string]string {
	out := map[string]string{}
	for k, v := range labels {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

// positive checks that the samples of name matching labels add up to more than zero.
func positive(ms framework.Metrics, name string, labels map[string]string) error {
	if ms.Sum(name, labels) > 0 {
		return nil
	}
	return fmt.Errorf("no %s matching %v; exported:\n%s", name, labels, ms.Describe(name))
}

func allPositive(ms framework.Metrics, name string, labelSets ...map[string]string) error {
	for _, l := range labelSets {
		if err := positive(ms, name, l); err != nil {
			return err
		}
	}
	return nil
}

func TestKubernetesLabels(t *testing.T) {
	eventually(t, waitMetrics, func(ms framework.Metrics) error {
		return allPositive(ms, "tcplens_tcp_connections_opened_total",
			with(clientToServer(framework.BulkPort), "role", "client"),
			with(serverToClient(framework.BulkPort), "role", "server"))
	})

	ms, err := cluster.Scrape(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ms.Select("tcplens_tcp_connections_opened_total", clientToServer(framework.BulkPort)) {
		if !strings.HasPrefix(s.Labels["local_pod"], framework.ClientWorkload+"-") {
			t.Errorf("local_pod = %q, want a pod of the client Deployment", s.Labels["local_pod"])
		}
	}
	for _, s := range ms {
		if _, ok := s.Labels["local_addr"]; ok {
			t.Fatalf("%s has a local_addr label: the agent is not in Kubernetes mode", s.Name)
		}
	}
}

func TestConnectionsClosed(t *testing.T) {
	eventually(t, waitMetrics, func(ms framework.Metrics) error {
		return allPositive(ms, "tcplens_tcp_connections_closed_total",
			with(clientToServer(framework.BulkPort), "role", "client"),
			with(serverToClient(framework.BulkPort), "role", "server"))
	})
}

// TestRetransmits checks that the injected loss shows up as retransmits by the server of its
// bulk transfers to the client.
func TestRetransmits(t *testing.T) {
	eventually(t, waitMetrics, func(ms framework.Metrics) error {
		return positive(ms, "tcplens_tcp_retransmits_total",
			with(serverToClient(framework.BulkPort), "role", "server", "state", "ESTABLISHED"))
	})
}

// TestRTT checks that the injected delay shows up in the RTT both sides measure. The kernel's
// smoothed RTT can settle a few microseconds under the delay (19.994 ms for 20 ms was seen), so
// the lower bound leaves 10%.
func TestRTT(t *testing.T) {
	for name, labels := range map[string]map[string]string{
		"server": with(serverToClient(framework.BulkPort), "role", "server"),
		"client": with(clientToServer(framework.BulkPort), "role", "client"),
	} {
		t.Run(name, func(t *testing.T) {
			eventually(t, waitMetrics, func(ms framework.Metrics) error {
				return meanBetween(ms, "tcplens_tcp_rtt_seconds", labels, injectedDelay*9/10, time.Second)
			})
		})
	}
}

// TestConnectLatency checks successful connects, which wait one round trip for the SYN-ACK.
func TestConnectLatency(t *testing.T) {
	labels := with(clientToServer(framework.BulkPort), "result", "ok")
	eventually(t, waitMetrics, func(ms framework.Metrics) error {
		return meanBetween(ms, "tcplens_tcp_connect_duration_seconds", labels, injectedDelay, time.Second)
	})
}

// TestConnectRefused checks connects to a Service whose target port has no listener.
func TestConnectRefused(t *testing.T) {
	closed := map[string]string{
		"local_workload": framework.ClientWorkload, "remote_workload": framework.ClosedService,
		"remote_kind": "service", "port": framework.ClosedPort,
	}
	eventually(t, waitMetrics, func(ms framework.Metrics) error {
		if err := positive(ms, "tcplens_tcp_connect_duration_seconds_count", with(closed, "result", "refused")); err != nil {
			return err
		}
		return positive(ms, "tcplens_tcp_resets_total", with(closed, "direction", "received"))
	})

	ms, err := cluster.Scrape(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if ok := ms.Sum("tcplens_tcp_connect_duration_seconds_count", with(closed, "result", "ok")); ok != 0 {
		t.Errorf("%g connects to the closed port counted as ok", ok)
	}
}

// TestDrops checks drop reasons: the SYNs of connects to the closed Service reach a server pod
// that has no socket on the port, which drops them with reason no_socket. The packet has no
// socket, so the server pod is found by its IP address.
func TestDrops(t *testing.T) {
	labels := map[string]string{
		"local_namespace": framework.WorkloadNamespace, "local_workload": framework.ServerWorkload,
		"remote_namespace": framework.WorkloadNamespace, "remote_workload": framework.ClientWorkload,
		"remote_kind": "deployment", "reason": "no_socket",
	}
	eventually(t, waitMetrics, func(ms framework.Metrics) error {
		return positive(ms, "tcplens_tcp_drops_total", labels)
	})
}

// TestResets checks connections the server aborts: a reset sent by the server and received by
// the client.
func TestResets(t *testing.T) {
	eventually(t, waitMetrics, func(ms framework.Metrics) error {
		return allPositive(ms, "tcplens_tcp_resets_total",
			with(serverToClient(framework.ResetPort), "role", "server", "direction", "sent"),
			with(clientToServer(framework.ResetPort), "role", "client", "direction", "received"))
	})
}

func meanBetween(ms framework.Metrics, histogram string, labels map[string]string, lo, hi time.Duration) error {
	mean, ok := ms.Mean(histogram, labels)
	if !ok {
		return fmt.Errorf("no %s observations matching %v", histogram, labels)
	}
	if got := time.Duration(mean * float64(time.Second)); got < lo || got > hi {
		return fmt.Errorf("mean %s matching %v = %s, want between %s and %s", histogram, labels, got, lo, hi)
	}
	return nil
}
