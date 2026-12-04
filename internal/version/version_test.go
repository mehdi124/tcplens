package version

import (
	"runtime"
	"strings"
	"testing"
)

func TestGet(t *testing.T) {
	oldV, oldC, oldD := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = oldV, oldC, oldD })
	Version, Commit, Date = "v1.2.3", "abc1234", "2026-12-05"

	got := Get()
	if got.Version != "v1.2.3" || got.Commit != "abc1234" || got.Date != "2026-12-05" {
		t.Fatalf("unexpected build info: %+v", got)
	}
	if got.GoVersion != runtime.Version() {
		t.Errorf("GoVersion = %q, want %q", got.GoVersion, runtime.Version())
	}
	if want := runtime.GOOS + "/" + runtime.GOARCH; got.Platform != want {
		t.Errorf("Platform = %q, want %q", got.Platform, want)
	}
}

func TestInfoString(t *testing.T) {
	s := Info{Version: "v0.1.0", Commit: "deadbee", Date: "today", GoVersion: "go1.24", Platform: "linux/amd64"}.String()
	for _, want := range []string{"tcplens v0.1.0", "commit deadbee", "built today", "go1.24", "linux/amd64"} {
		if !strings.Contains(s, want) {
			t.Errorf("String() = %q, missing %q", s, want)
		}
	}
}
