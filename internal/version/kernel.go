package version

import (
	"os"
	"strings"
)

// osReleasePath is a variable so tests can point it at a fixture.
var osReleasePath = "/proc/sys/kernel/osrelease"

// KernelRelease returns the running kernel release (uname -r), or "unknown" if it cannot be read.
func KernelRelease() string {
	b, err := os.ReadFile(osReleasePath)
	if err != nil {
		return "unknown"
	}
	if s := strings.TrimSpace(string(b)); s != "" {
		return s
	}
	return "unknown"
}
