//go:build linux

package bpf

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/features"

	"github.com/mehdi124/tcplens/internal/hist"
)

// TestBPFHistogramMatchesGo runs bpf/hist.h in the kernel and checks that every value lands
// in the same slot as hist.Hist.Record puts it in user space.
func TestBPFHistogramMatchesGo(t *testing.T) {
	requireBPF(t)
	// The test program is a syscall program, which only Linux 5.14+ runs. The agent has none.
	if err := features.HaveProgramType(ebpf.Syscall); err != nil {
		t.Skipf("syscall programs: %v", err)
	}

	var objs histtestObjects
	if err := loadHisttestObjects(&objs, nil); err != nil {
		t.Fatalf("load: %v", verifierDetail(err))
	}
	defer objs.Close()

	values := [16]uint64{0, 1, 2, 3, 7, 8, 999, 1000, 1024, 50_000, 65_535, 65_536,
		1 << 22, 1 << 23, 1 << 30, 1 << 40}
	var ctx bytes.Buffer
	if err := binary.Write(&ctx, binary.NativeEndian, values); err != nil {
		t.Fatal(err)
	}
	if _, err := objs.RecordValues.Run(&ebpf.RunOptions{Context: ctx.Bytes()}); err != nil {
		t.Skipf("BPF_PROG_RUN for syscall programs is not supported here: %v", err)
	}

	var perCPU []hist.Hist
	if err := objs.TestHist.Lookup(uint32(0), &perCPU); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	got := sumHists(perCPU)

	var want hist.Hist
	for _, v := range values {
		want.Record(v)
	}
	if got != want {
		t.Errorf("kernel and Go disagree:\nkernel %+v\n    go %+v", got, want)
	}
}
