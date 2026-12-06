package kube

import (
	"net/netip"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/flow"
)

type fakeMeta struct {
	byUID map[string]*corev1.Pod
	byIP  map[netip.Addr]*corev1.Pod
	peers map[netip.Addr]Workload
}

func (f fakeMeta) PodByUID(uid string) (*corev1.Pod, bool)   { p, ok := f.byUID[uid]; return p, ok }
func (f fakeMeta) PodByIP(ip netip.Addr) (*corev1.Pod, bool) { p, ok := f.byIP[ip]; return p, ok }
func (f fakeMeta) Peer(ip netip.Addr) (Workload, bool)       { w, ok := f.peers[ip]; return w, ok }

type fakeCgroups map[uint64]string

func (f fakeCgroups) PodUID(id uint64) string { return f[id] }

func TestResolver(t *testing.T) {
	web := pod("shop", "web-abc12-x", "uid-web", "10.0.0.5")
	web.OwnerReferences = owned("ReplicaSet", "web-abc12")
	proxy := pod("kube-system", "proxy-x", "uid-proxy", "192.168.1.10")
	proxy.Spec.HostNetwork = true
	proxy.OwnerReferences = owned("DaemonSet", "kube-proxy")

	meta := fakeMeta{
		byUID: map[string]*corev1.Pod{"uid-web": web, "uid-proxy": proxy},
		byIP:  map[netip.Addr]*corev1.Pod{addr("10.0.0.5"): web},
		peers: map[netip.Addr]Workload{
			addr("10.0.0.5"):     {"shop", "web", KindDeployment},
			addr("10.96.0.10"):   {"kube-system", "kube-dns", KindService},
			addr("192.168.1.11"): {"", "node-2", KindNode},
		},
	}
	r := NewResolver(meta, fakeCgroups{100: "uid-proxy", 200: "uid-gone"})

	webSide := collector.Side{Namespace: "shop", Pod: "web-abc12-x", Workload: "web"}
	localTests := []struct {
		name string
		key  flow.Key
		want collector.Side
	}{
		{"by cgroup on the host network", flow.Key{Local: addr("192.168.1.10"), Cgroup: 100},
			collector.Side{Namespace: "kube-system", Pod: "proxy-x", Workload: "kube-proxy"}},
		{"by IP", flow.Key{Local: addr("10.0.0.5")}, webSide},
		{"cgroup of a deleted pod falls back to IP", flow.Key{Local: addr("10.0.0.5"), Cgroup: 200}, webSide},
		{"host process", flow.Key{Local: addr("192.168.1.10"), Cgroup: 1}, collector.Side{Workload: WorkloadHost}},
	}
	for _, tt := range localTests {
		if got := r.Local(tt.key); got != tt.want {
			t.Errorf("Local %s = %+v, want %+v", tt.name, got, tt.want)
		}
	}

	remoteTests := []struct {
		ip   string
		want collector.Side
	}{
		{"10.0.0.5", collector.Side{Namespace: "shop", Workload: "web", Kind: KindDeployment}},
		{"10.96.0.10", collector.Side{Namespace: "kube-system", Workload: "kube-dns", Kind: KindService}},
		{"192.168.1.11", collector.Side{Workload: "node-2", Kind: KindNode}},
		{"127.0.0.1", collector.Side{Workload: WorkloadLocalhost, Kind: KindLoopback}},
		{"::1", collector.Side{Workload: WorkloadLocalhost, Kind: KindLoopback}},
		{"203.0.113.7", collector.Side{Workload: "203.0.113.7", Kind: KindExternal}},
	}
	for _, tt := range remoteTests {
		if got := r.Remote(flow.Key{Remote: addr(tt.ip)}); got != tt.want {
			t.Errorf("Remote(%s) = %+v, want %+v", tt.ip, got, tt.want)
		}
	}

	// Without cgroups, host network pods are not found.
	if got := NewResolver(meta, nil).Local(flow.Key{Local: addr("192.168.1.10"), Cgroup: 100}); got.Workload != WorkloadHost {
		t.Errorf("Local without cgroups = %+v", got)
	}
}
