//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mehdi124/tcplens/test/e2e/framework"
)

// The kernel programs every agent attaches.
var wantPrograms = []string{
	"handle_retransmit", "handle_set_state", "handle_tcp_probe", "handle_send_reset", "handle_receive_reset",
}

func TestAgentsHealthy(t *testing.T) {
	nodes, err := cluster.Kubectl(t.Context(), "get", "nodes", "-o", "name")
	if err != nil {
		t.Fatal(err)
	}
	wantAgents := len(strings.Fields(nodes))

	eventually(t, 2*time.Minute, func(ms framework.Metrics) error {
		if got := ms.Sum("tcplens_agent_build_info", nil); int(got) != wantAgents {
			return fmt.Errorf("%g agents report build info, want one per node (%d)", got, wantAgents)
		}
		for _, p := range wantPrograms {
			if got := ms.Sum("tcplens_agent_bpf_program_info", map[string]string{"program": p}); int(got) != wantAgents {
				return fmt.Errorf("program %s attached on %g agents, want %d:\n%s",
					p, got, wantAgents, ms.Describe("tcplens_agent_bpf_program_info"))
			}
		}
		if got := ms.Sum("tcplens_agent_collect_errors_total", nil); got != 0 {
			return fmt.Errorf("%g collect errors", got)
		}
		if got := ms.Sum("tcplens_agent_collect_duration_seconds_count", nil); got == 0 {
			return fmt.Errorf("no collections yet")
		}
		return nil
	})
}

func TestAgentRunsUnprivileged(t *testing.T) {
	pods, err := cluster.AgentPods(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out, err := cluster.Kubectl(t.Context(), "-n", framework.AgentNamespace, "get", "pod", pods[0], "-o",
		"jsonpath={.spec.containers[0].securityContext.privileged} {.spec.containers[0].securityContext.capabilities.add}")
	if err != nil {
		t.Fatal(err)
	}
	if want := `false ["BPF","PERFMON","SYS_RESOURCE"]`; out != want {
		t.Errorf("security context = %s, want %s", out, want)
	}
}
