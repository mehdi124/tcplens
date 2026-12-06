package kube

import (
	"net/netip"

	corev1 "k8s.io/api/core/v1"

	"github.com/mehdi124/tcplens/internal/collector"
	"github.com/mehdi124/tcplens/internal/flow"
)

// Label values for ends of a flow that are not pods.
const (
	// WorkloadHost is the local workload of sockets that belong to no pod: processes on the
	// node itself, such as the kubelet.
	WorkloadHost = "host"
	// WorkloadLocalhost is the remote workload of loopback connections.
	WorkloadLocalhost = "localhost"
	// KindLoopback is the remote kind of loopback connections.
	KindLoopback = "loopback"
	// KindExternal is the remote kind of addresses outside the cluster. Their workload is the
	// IP address.
	KindExternal = "external"
)

// Metadata is what the resolver needs from the cluster. Cache implements it.
type Metadata interface {
	PodByUID(uid string) (*corev1.Pod, bool)
	PodByIP(ip netip.Addr) (*corev1.Pod, bool)
	Peer(ip netip.Addr) (Workload, bool)
}

// Cgroups maps socket cgroup ids to pod UIDs. cgroup.Resolver implements it.
type Cgroups interface {
	PodUID(id uint64) string
}

// Resolver names flows by pod and workload. It implements collector.Resolver.
type Resolver struct {
	meta    Metadata
	cgroups Cgroups
}

// NewResolver returns a resolver. cgroups may be nil (cgroup v1 hosts): local sockets are then
// found by IP address only, which misses pods on the host network.
func NewResolver(meta Metadata, cgroups Cgroups) *Resolver {
	return &Resolver{meta: meta, cgroups: cgroups}
}

// Local names the local end of a flow by pod: first by the socket's cgroup, which also works
// for pods on the host network, then by the local IP address.
func (r *Resolver) Local(k flow.Key) collector.Side {
	if r.cgroups != nil {
		if uid := r.cgroups.PodUID(k.Cgroup); uid != "" {
			if p, ok := r.meta.PodByUID(uid); ok {
				return podSide(p)
			}
		}
	}
	if p, ok := r.meta.PodByIP(k.Local); ok {
		return podSide(p)
	}
	return collector.Side{Workload: WorkloadHost}
}

// Remote names the remote end of a flow by workload, Service or node; other addresses are
// external and named by IP address.
func (r *Resolver) Remote(k flow.Key) collector.Side {
	if k.Remote.IsLoopback() {
		return collector.Side{Workload: WorkloadLocalhost, Kind: KindLoopback}
	}
	if w, ok := r.meta.Peer(k.Remote); ok {
		return collector.Side{Namespace: w.Namespace, Workload: w.Name, Kind: w.Kind}
	}
	return collector.Side{Workload: k.Remote.String(), Kind: KindExternal}
}

// Other implements collector.Resolver.
func (r *Resolver) Other() collector.Side {
	return collector.Side{Workload: collector.Other, Kind: collector.Other}
}

func podSide(p *corev1.Pod) collector.Side {
	return collector.Side{Namespace: p.Namespace, Pod: p.Name, Workload: WorkloadOf(p).Name}
}

var _ collector.Resolver = (*Resolver)(nil)
