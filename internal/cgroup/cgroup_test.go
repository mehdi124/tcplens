package cgroup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const uid = "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"

func TestPodUIDFromPath(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		// systemd cgroup driver
		{"/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod0f1e2d3c_4b5a_6978_8796_a5b4c3d2e1f0.slice/cri-containerd-abc.scope", uid},
		{"/kubepods.slice/kubepods-pod0f1e2d3c_4b5a_6978_8796_a5b4c3d2e1f0.slice", uid},
		// kind nodes nest the kubelet under its own slice
		{"/kubelet.slice/kubelet-kubepods.slice/kubelet-kubepods-besteffort.slice/kubelet-kubepods-besteffort-pod0f1e2d3c_4b5a_6978_8796_a5b4c3d2e1f0.slice/cri-containerd-abc.scope", uid},
		// cgroupfs driver
		{"/kubepods/burstable/pod0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0/0123456789ab", uid},
		{"/kubepods/pod0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", uid},
		// static pods use the manifest hash
		{"/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod98791f8fb4ce5a7fae209aa426f07c2a.slice/cri-containerd-x.scope", "98791f8fb4ce5a7fae209aa426f07c2a"},
		{"/kubepods/burstable/pod98791f8fb4ce5a7fae209aa426f07c2a/abc", "98791f8fb4ce5a7fae209aa426f07c2a"},
		// not pods
		{"/kubepods.slice/kubepods-burstable.slice", ""},
		{"/system.slice/containerd.service", ""},
		{"/user.slice/pod0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", ""},
		{"/kubepods/burstable/podnotauuid", ""},
	}
	for _, tt := range tests {
		got, ok := PodUIDFromPath(tt.path)
		if got != tt.want || ok != (tt.want != "") {
			t.Errorf("PodUIDFromPath(%q) = %q, %v; want %q", tt.path, got, ok, tt.want)
		}
	}
}

func mkdir(t *testing.T, root, rel string) uint64 {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	ino, ok := inode(fi)
	if !ok {
		t.Skip("no inode numbers on this platform")
	}
	return ino
}

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cgroup.controllers"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestResolver(t *testing.T) {
	root := fixture(t)
	pod := mkdir(t, root, "kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod0f1e2d3c_4b5a_6978_8796_a5b4c3d2e1f0.slice")
	ctr := mkdir(t, root, "kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod0f1e2d3c_4b5a_6978_8796_a5b4c3d2e1f0.slice/cri-containerd-abc.scope")
	host := mkdir(t, root, "system.slice/sshd.service")

	r, err := New(root, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	r.now = func() time.Time { return now }

	if got := r.PodUID(ctr); got != uid {
		t.Errorf("container cgroup: got %q", got)
	}
	if got := r.PodUID(pod); got != uid {
		t.Errorf("pod cgroup: got %q", got)
	}
	if got := r.PodUID(host); got != "" {
		t.Errorf("host cgroup: got %q", got)
	}
	if got := r.PodUID(0); got != "" {
		t.Errorf("id 0: got %q", got)
	}

	// A container that starts later is found by the next walk, but walks are rate limited.
	r.lastScan = now
	late := mkdir(t, root, "kubepods/besteffort/pod11111111-2222-3333-4444-555555555555/ctr")
	if got := r.PodUID(late); got != "" {
		t.Errorf("walked again before the minimum interval: got %q", got)
	}
	now = now.Add(time.Minute)
	if got := r.PodUID(late); got != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("new container: got %q", got)
	}

	// Removed cgroups are forgotten on the next walk.
	if err := os.RemoveAll(filepath.Join(root, "system.slice")); err != nil {
		t.Fatal(err)
	}
	if err := r.Scan(); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.pods[host]; ok {
		t.Error("removed cgroup still known")
	}
	if r.Len() == 0 {
		t.Error("Len() = 0")
	}
}

func TestNewRejectsCgroupV1(t *testing.T) {
	if _, err := New(t.TempDir(), time.Second); !errors.Is(err, ErrNotCgroup2) {
		t.Errorf("err = %v, want ErrNotCgroup2", err)
	}
}
