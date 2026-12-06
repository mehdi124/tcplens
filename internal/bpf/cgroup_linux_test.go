//go:build linux

package bpf

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mehdi124/tcplens/internal/flow"
)

const helperDialEnv = "TCPLENS_TEST_HELPER_DIAL"

// TestHelperDialer is not a test: TestBPFRecordsSocketCgroup runs the test binary again with
// helperDialEnv set, in another cgroup, to open one connection from there.
func TestHelperDialer(t *testing.T) {
	addr := os.Getenv(helperDialEnv)
	if addr == "" {
		t.Skip("helper process for TestBPFRecordsSocketCgroup")
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	_, _ = c.Read(make([]byte, 1)) // wait for the server to close
	_ = c.Close()
	os.Exit(0)
}

func TestBPFRecordsSocketCgroup(t *testing.T) {
	forEachModeAndFamily(t, testBPFRecordsSocketCgroup)
}

// testBPFRecordsSocketCgroup connects from a child process in its own cgroup and checks that the
// client socket carries the child's cgroup id and the accepted socket the test's own cgroup id.
func testBPFRecordsSocketCgroup(t *testing.T, p *Programs, fam family) {
	self := ownCgroupDir(t)
	child, err := os.MkdirTemp(self, "tcplens-test-")
	if err != nil {
		t.Skipf("cannot create a child cgroup: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(child) })
	dir, err := os.Open(child)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()

	ln, err := net.Listen(fam.network, fam.listen)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperDialer$")
	cmd.Env = append(os.Environ(), helperDialEnv+"="+ln.Addr().String())
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(dir.Fd())}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot run a process in a child cgroup: %v: %s", err, out)
	}

	conns, err := p.Connections()
	if err != nil {
		t.Fatal(err)
	}
	selfID, childID := inode(t, self), inode(t, child)
	var client, server int
	for _, c := range conns {
		if flow.ConnEvent(c.Key.Tag) != flow.ConnOpened {
			continue
		}
		switch {
		case c.Key.RemotePort == port:
			client++
			if c.Key.Cgroup != childID {
				t.Errorf("client socket cgroup = %d, want the child's %d", c.Key.Cgroup, childID)
			}
		case c.Key.LocalPort == port:
			server++
			if c.Key.Cgroup != selfID {
				t.Errorf("accepted socket cgroup = %d, want the listener's %d", c.Key.Cgroup, selfID)
			}
		}
	}
	if client != 1 || server != 1 {
		t.Errorf("found %d client and %d server flows, want 1 and 1", client, server)
	}
}

// ownCgroupDir returns the cgroup v2 directory of the test process.
func ownCgroupDir(t *testing.T) string {
	t.Helper()
	f, err := os.Open("/proc/self/cgroup")
	if err != nil {
		t.Skipf("no cgroup information: %v", err)
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if path, ok := strings.CutPrefix(s.Text(), "0::"); ok {
			return filepath.Join("/sys/fs/cgroup", path)
		}
	}
	t.Skip("cgroup v2 is not mounted")
	return ""
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Sys().(*syscall.Stat_t).Ino
}
