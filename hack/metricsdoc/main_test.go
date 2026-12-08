package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// TestReferenceUpToDate fails when docs/metrics.md does not match the registry. Run `make docs`.
func TestReferenceUpToDate(t *testing.T) {
	want, err := Render()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../" + defaultOutput)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is out of date: run `make docs`", defaultOutput)
	}
}

func TestReferenceListsEveryMetric(t *testing.T) {
	doc, err := Render()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"tcplens_tcp_retransmits_total", "tcplens_tcp_rtt_seconds", "tcplens_tcp_connect_duration_seconds",
		"tcplens_tcp_resets_total", "tcplens_tcp_drops_total", "tcplens_tcp_connections_opened_total", "tcplens_tcp_connections_closed_total",
		"tcplens_agent_build_info", "tcplens_agent_bpf_program_info", "tcplens_agent_collect_errors_total",
		"tcplens_agent_collect_duration_seconds",
	} {
		if !strings.Contains(string(doc), "`"+name+"`") {
			t.Errorf("reference does not list %s", name)
		}
	}
}
