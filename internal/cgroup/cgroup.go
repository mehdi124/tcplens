// Package cgroup maps the cgroup v2 ids recorded by the eBPF programs to the Kubernetes pod that
// owns the cgroup. The kubelet puts every pod in a cgroup whose path contains the pod UID, for
// example
//
//	/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod<uid>.slice/cri-containerd-<id>.scope
//	/kubepods/burstable/pod<uid>/<container-id>
//
// and a cgroup id is the inode number of its directory in the cgroup v2 file system. The
// resolver walks that file system once, and walks it again when it is asked about an id it has
// not seen, which happens when a new container starts.
package cgroup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// DefaultRoot is where the cgroup v2 file system is mounted.
const DefaultRoot = "/sys/fs/cgroup"

// DefaultMinRescan is the shortest time between two walks of the cgroup file system.
const DefaultMinRescan = 5 * time.Second

// ErrNotCgroup2 is returned when the root is not a cgroup v2 file system.
var ErrNotCgroup2 = errors.New("not a cgroup v2 file system")

// podUID matches the pod UID in a kubelet cgroup path segment. The systemd cgroup driver writes
// the UID with underscores instead of dashes. Static pods have no API UID; the kubelet uses the
// hash of their manifest, 32 hex digits, which the mirror pod carries in an annotation.
var podUID = regexp.MustCompile(`(?:^|-)pod([0-9a-f]{8}[-_][0-9a-f]{4}[-_][0-9a-f]{4}[-_][0-9a-f]{4}[-_][0-9a-f]{12}|[0-9a-f]{32})(?:\.slice)?$`)

// PodUIDFromPath returns the UID of the pod a cgroup path belongs to.
func PodUIDFromPath(path string) (string, bool) {
	if !strings.Contains(path, "kubepods") {
		return "", false
	}
	for seg := range strings.SplitSeq(path, "/") {
		if m := podUID.FindStringSubmatch(seg); m != nil {
			return strings.ReplaceAll(m[1], "_", "-"), true
		}
	}
	return "", false
}

// Resolver maps cgroup ids to pod UIDs. It is safe for concurrent use.
type Resolver struct {
	root      string
	minRescan time.Duration
	now       func() time.Time

	mu       sync.Mutex
	pods     map[uint64]string // every cgroup id seen in the last walk; "" outside pods
	lastScan time.Time
}

// New returns a resolver for the cgroup v2 file system mounted at root. It fails if root is not
// cgroup v2 (on cgroup v1 hosts pods are still resolved by IP address).
func New(root string, minRescan time.Duration) (*Resolver, error) {
	if _, err := os.Stat(filepath.Join(root, "cgroup.controllers")); err != nil {
		return nil, fmt.Errorf("%s: %w", root, ErrNotCgroup2)
	}
	r := &Resolver{root: root, minRescan: minRescan, now: time.Now}
	return r, r.Scan()
}

// Scan walks the cgroup file system and replaces the known ids.
func (r *Resolver) Scan() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.scanLocked()
}

func (r *Resolver) scanLocked() error {
	r.lastScan = r.now()
	pods := make(map[uint64]string, len(r.pods))
	err := filepath.WalkDir(r.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Cgroups disappear while we walk; skip them.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil //nolint:nilerr // removed during the walk
		}
		ino, ok := inode(fi)
		if !ok {
			return nil
		}
		rel := strings.TrimPrefix(path, r.root)
		uid, _ := PodUIDFromPath(rel)
		pods[ino] = uid
		return nil
	})
	if err != nil {
		return fmt.Errorf("walk %s: %w", r.root, err)
	}
	r.pods = pods
	return nil
}

// PodUID returns the UID of the pod that owns the cgroup, or "" if the cgroup is not part of a
// pod. An unknown id triggers a new walk, at most once per minimum rescan interval.
func (r *Resolver) PodUID(id uint64) string {
	if id == 0 {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if uid, ok := r.pods[id]; ok {
		return uid
	}
	if r.now().Sub(r.lastScan) < r.minRescan {
		return ""
	}
	if err := r.scanLocked(); err != nil {
		return ""
	}
	return r.pods[id]
}

// Len returns the number of cgroups found by the last walk.
func (r *Resolver) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pods)
}
