package bpf

import (
	"testing"

	"github.com/cilium/ebpf/btf"
)

func TestDropReasonNames(t *testing.T) {
	e := &btf.Enum{Name: "skb_drop_reason", Values: []btf.EnumValue{
		{Name: "SKB_NOT_DROPPED_YET", Value: 0},
		{Name: "SKB_CONSUMED", Value: 1},
		{Name: "SKB_DROP_REASON_NOT_SPECIFIED", Value: 2},
		{Name: "SKB_DROP_REASON_NO_SOCKET", Value: 3},
		{Name: "SKB_DROP_REASON_NETFILTER_DROP", Value: 9},
		{Name: "SKB_DROP_REASON_MAX", Value: 300},
	}}
	name := dropReasonNamer(dropReasonNames(e))
	for tag, want := range map[uint8]string{
		1:               "consumed",
		2:               "not_specified",
		3:               "no_socket",
		9:               "netfilter_drop",
		42:              "reason_42",
		DropReasonOther: "other",
	} {
		if got := name(tag); got != want {
			t.Errorf("name(%d) = %q, want %q", tag, got, want)
		}
	}
}

func TestDropReasonsWithoutKernelBTF(t *testing.T) {
	// Must never panic; on hosts without kernel BTF reasons are named by number.
	if got := DropReasons()(DropReasonOther); got != "other" {
		t.Errorf("DropReasons()(255) = %q, want other", got)
	}
}
