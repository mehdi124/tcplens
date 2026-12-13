//go:build linux

package bpf

import (
	"testing"

	"github.com/cilium/ebpf/asm"
)

func TestUseLegacyProbeRead(t *testing.T) {
	insns := asm.Instructions{
		asm.FnProbeReadKernel.Call(),
		asm.FnMapLookupElem.Call(),
		asm.Mov.Imm(asm.R0, int32(asm.FnProbeReadKernel)), // not a call: left alone
		asm.Return(),
	}
	useLegacyProbeRead(insns)
	if insns[0].Constant != int64(asm.FnProbeRead) {
		t.Errorf("probe_read_kernel call not replaced: %v", insns[0])
	}
	if insns[1].Constant != int64(asm.FnMapLookupElem) || insns[2].Constant != int64(asm.FnProbeReadKernel) {
		t.Errorf("other instructions changed: %v", insns)
	}
}

func TestLoadEnvAllows(t *testing.T) {
	noBTF := loadEnv{opts: Options{AttachMode: AttachAuto}}
	for typ, want := range map[string]bool{"tp_btf": false, "fentry": false, "raw_tp": true} {
		if got := noBTF.allows(typ); got != want {
			t.Errorf("without kernel BTF allows(%s) = %v, want %v", typ, got, want)
		}
	}
	if !(loadEnv{opts: Options{AttachMode: AttachAuto}, builtinBTF: true, tracing: true}).allows("tp_btf") {
		t.Error("tp_btf refused on a kernel with tracing programs")
	}
	// Linux 5.4 can have BTF of its own but cannot run tracing programs.
	btfNoTracing := loadEnv{opts: Options{AttachMode: AttachAuto}, builtinBTF: true}
	for typ, want := range map[string]bool{"tp_btf": false, "fentry": false, "raw_tp": true} {
		if got := btfNoTracing.allows(typ); got != want {
			t.Errorf("with BTF but no tracing programs allows(%s) = %v, want %v", typ, got, want)
		}
	}
}
