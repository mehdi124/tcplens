package bpf

import (
	"strconv"
	"strings"

	"github.com/cilium/ebpf/btf"
)

// DropReasonOther is the tag of drops whose reason does not fit in a flow_key tag. It matches
// DROP_REASON_OTHER in bpf/drop.bpf.c.
const DropReasonOther = 255

// DropReasons names the drop reasons the drops map is tagged with. The values of
// enum skb_drop_reason change between kernel versions, so the names are read from the running
// kernel's BTF. If they cannot be read, reasons are named by number ("reason_5").
func DropReasons() func(tag uint8) string {
	names := map[uint8]string{}
	if spec, err := btf.LoadKernelSpec(); err == nil {
		var e *btf.Enum
		if err := spec.TypeByName("skb_drop_reason", &e); err == nil {
			names = dropReasonNames(e)
		}
	}
	return dropReasonNamer(names)
}

// dropReasonNames maps enum skb_drop_reason values to label values: SKB_DROP_REASON_TCP_CSUM
// becomes tcp_csum.
func dropReasonNames(e *btf.Enum) map[uint8]string {
	names := map[uint8]string{}
	for _, v := range e.Values {
		if v.Value >= DropReasonOther {
			continue
		}
		name, ok := strings.CutPrefix(v.Name, "SKB_DROP_REASON_")
		if !ok {
			name = strings.TrimPrefix(v.Name, "SKB_") // SKB_NOT_DROPPED_YET, SKB_CONSUMED
		}
		names[uint8(v.Value)] = strings.ToLower(name)
	}
	return names
}

func dropReasonNamer(names map[uint8]string) func(uint8) string {
	return func(tag uint8) string {
		if tag == DropReasonOther {
			return "other"
		}
		if n, ok := names[tag]; ok {
			return n
		}
		return "reason_" + strconv.Itoa(int(tag))
	}
}
