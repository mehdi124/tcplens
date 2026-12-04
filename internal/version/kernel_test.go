package version

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKernelRelease(t *testing.T) {
	old := osReleasePath
	t.Cleanup(func() { osReleasePath = old })
	dir := t.TempDir()

	osReleasePath = filepath.Join(dir, "missing")
	if got := KernelRelease(); got != "unknown" {
		t.Errorf("missing file: got %q, want unknown", got)
	}

	osReleasePath = filepath.Join(dir, "osrelease")
	if err := os.WriteFile(osReleasePath, []byte("6.8.0-45-generic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := KernelRelease(); got != "6.8.0-45-generic" {
		t.Errorf("got %q, want 6.8.0-45-generic", got)
	}

	if err := os.WriteFile(osReleasePath, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := KernelRelease(); got != "unknown" {
		t.Errorf("empty file: got %q, want unknown", got)
	}
}
