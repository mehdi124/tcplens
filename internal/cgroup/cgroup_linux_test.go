//go:build linux

package cgroup

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestResolverOnHost walks the real cgroup file system and finds the test's own cgroup.
func TestResolverOnHost(t *testing.T) {
	r, err := New(DefaultRoot, time.Second)
	if err != nil {
		t.Skipf("no cgroup v2: %v", err)
	}
	f, err := os.Open("/proc/self/cgroup")
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		path, ok := strings.CutPrefix(s.Text(), "0::")
		if !ok {
			continue
		}
		fi, err := os.Stat(filepath.Join(DefaultRoot, path))
		if err != nil {
			t.Skip(err)
		}
		ino, _ := inode(fi)
		r.mu.Lock()
		_, found := r.pods[ino]
		r.mu.Unlock()
		if !found {
			t.Errorf("own cgroup %s (id %d) not found in %d cgroups", path, ino, r.Len())
		}
		return
	}
	t.Skip("cgroup v2 not in /proc/self/cgroup")
}
