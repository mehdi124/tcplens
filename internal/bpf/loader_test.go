package bpf

import (
	"errors"
	"testing"
)

func TestParseAttachMode(t *testing.T) {
	for in, want := range map[string]AttachMode{"": AttachAuto, "auto": AttachAuto, "tp_btf": AttachTPBTF, "fentry": AttachFentry, "raw_tp": AttachRawTP} {
		got, err := ParseAttachMode(in)
		if err != nil || got != want {
			t.Errorf("ParseAttachMode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseAttachMode("kprobe"); err == nil {
		t.Error("ParseAttachMode(kprobe) succeeded")
	}
}

func TestAttachModeAllows(t *testing.T) {
	tests := []struct {
		mode AttachMode
		typ  string
		want bool
	}{
		{"", "tp_btf", true}, {AttachAuto, "fentry", true},
		{AttachTPBTF, "tp_btf", true}, {AttachTPBTF, "fentry", false},
		{AttachFentry, "fentry", true}, {AttachFentry, "tp_btf", false},
		{AttachAuto, "raw_tp", true}, {AttachRawTP, "raw_tp", true}, {AttachRawTP, "fentry", false},
	}
	for _, tt := range tests {
		if got := tt.mode.allows(tt.typ); got != tt.want {
			t.Errorf("%q.allows(%q) = %v, want %v", tt.mode, tt.typ, got, tt.want)
		}
	}
}

func TestFeatureError(t *testing.T) {
	inner := errors.New("attach failed")
	err := FeatureError{Feature: FeatureRTT, Err: inner}
	if err.Error() != "feature rtt: attach failed" || !errors.Is(err, inner) {
		t.Errorf("FeatureError = %q", err)
	}
}
