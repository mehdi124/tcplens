// Package kube keeps the Kubernetes metadata tcplens needs to label flows: which pod owns an IP
// address or a pod UID, which Service owns a cluster IP and which node owns a node address.
//
// It watches pods, Services and nodes cluster-wide, and keeps only a few fields of each object
// (names, owner references, IP addresses), so memory stays small even in large clusters.
package kube

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	byIP  = "ip"
	byUID = "uid"
)

// NewClient returns a Kubernetes client from the given kubeconfig file, or from the in-cluster
// service account when kubeconfig is empty.
func NewClient(kubeconfig, userAgent string) (kubernetes.Interface, error) {
	var (
		cfg *rest.Config
		err error
	)
	if kubeconfig == "" {
		cfg, err = rest.InClusterConfig()
	} else {
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	}
	if err != nil {
		return nil, err
	}
	cfg.UserAgent = userAgent
	cfg.ContentType = "application/vnd.kubernetes.protobuf"
	cfg.AcceptContentTypes = "application/vnd.kubernetes.protobuf,application/json"
	return kubernetes.NewForConfig(cfg)
}

// InCluster reports whether the process runs in a Kubernetes pod.
func InCluster(getenv func(string) string) bool {
	return getenv("KUBERNETES_SERVICE_HOST") != "" && getenv("KUBERNETES_SERVICE_PORT") != ""
}

// Cache holds pods, Services and nodes indexed by IP address (and pods by UID).
type Cache struct {
	factory  informers.SharedInformerFactory
	pods     cache.SharedIndexInformer
	services cache.SharedIndexInformer
	nodes    cache.SharedIndexInformer
}

// NewCache creates the informers. Call Start, then WaitForSync.
func NewCache(client kubernetes.Interface, resync time.Duration) (*Cache, error) {
	f := informers.NewSharedInformerFactoryWithOptions(client, resync, informers.WithTransform(trim))
	c := &Cache{
		factory:  f,
		pods:     f.Core().V1().Pods().Informer(),
		services: f.Core().V1().Services().Informer(),
		nodes:    f.Core().V1().Nodes().Informer(),
	}
	err := errors.Join(
		c.pods.AddIndexers(cache.Indexers{byIP: podIPs, byUID: podUID}),
		c.services.AddIndexers(cache.Indexers{byIP: serviceIPs}),
		c.nodes.AddIndexers(cache.Indexers{byIP: nodeIPs}),
	)
	if err != nil {
		return nil, fmt.Errorf("add indexers: %w", err)
	}
	return c, nil
}

// Start starts watching. It returns immediately; the watches stop when ctx is canceled.
func (c *Cache) Start(ctx context.Context) { c.factory.Start(ctx.Done()) }

// WaitForSync blocks until every informer has listed its objects once, or ctx is done.
func (c *Cache) WaitForSync(ctx context.Context) error {
	for typ, ok := range c.factory.WaitForCacheSync(ctx.Done()) {
		if !ok {
			return fmt.Errorf("list %s: %w", typ, context.Cause(ctx))
		}
	}
	return nil
}

// Shutdown waits for the informer goroutines to exit after the Start context is canceled.
func (c *Cache) Shutdown() { c.factory.Shutdown() }

// PodByUID returns the pod with the given UID, or the mirror pod of the static pod with the given
// manifest hash.
func (c *Cache) PodByUID(uid string) (*corev1.Pod, bool) {
	return first[*corev1.Pod](c.pods.GetIndexer(), byUID, uid)
}

// PodByIP returns the running pod that owns the IP address. Pods on the host network are not
// indexed by IP: their address is the node's.
func (c *Cache) PodByIP(ip netip.Addr) (*corev1.Pod, bool) {
	return first[*corev1.Pod](c.pods.GetIndexer(), byIP, ip.Unmap().String())
}

// Peer returns what owns an IP address: a pod's workload, a Service (by cluster IP) or a node.
func (c *Cache) Peer(ip netip.Addr) (Workload, bool) {
	key := ip.Unmap().String()
	if pod, ok := c.PodByIP(ip); ok {
		return WorkloadOf(pod), true
	}
	if svc, ok := first[*corev1.Service](c.services.GetIndexer(), byIP, key); ok {
		return Workload{Namespace: svc.Namespace, Name: svc.Name, Kind: KindService}, true
	}
	if node, ok := first[*corev1.Node](c.nodes.GetIndexer(), byIP, key); ok {
		return Workload{Name: node.Name, Kind: KindNode}, true
	}
	return Workload{}, false
}

// first returns the first object in an index. An address is owned by one object at a time;
// during a pod IP reuse both pods may be listed briefly, and either answer is acceptable.
func first[T any](idx cache.Indexer, index, value string) (T, bool) {
	var zero T
	objs, err := idx.ByIndex(index, value)
	if err != nil || len(objs) == 0 {
		return zero, false
	}
	obj, ok := objs[0].(T)
	return obj, ok
}

func normalize(ips []string) []string {
	out := make([]string, 0, len(ips))
	for _, s := range ips {
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, a.Unmap().String())
		}
	}
	return out
}

func podIPs(obj any) ([]string, error) {
	pod, ok := obj.(*corev1.Pod)
	if !ok || pod.Spec.HostNetwork || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return nil, nil
	}
	ips := make([]string, 0, len(pod.Status.PodIPs)+1)
	for _, ip := range pod.Status.PodIPs {
		ips = append(ips, ip.IP)
	}
	if len(ips) == 0 && pod.Status.PodIP != "" {
		ips = append(ips, pod.Status.PodIP)
	}
	return normalize(ips), nil
}

// podUID indexes a pod by its UID and, for the mirror pod of a static pod, by the manifest hash
// the kubelet uses as UID for the pod's cgroup.
func podUID(obj any) ([]string, error) {
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return nil, nil
	}
	uids := []string{string(pod.UID)}
	if hash := pod.Annotations[corev1.MirrorPodAnnotationKey]; hash != "" {
		uids = append(uids, hash)
	}
	return uids, nil
}

func serviceIPs(obj any) ([]string, error) {
	svc, ok := obj.(*corev1.Service)
	if !ok {
		return nil, nil
	}
	ips := svc.Spec.ClusterIPs
	if len(ips) == 0 && svc.Spec.ClusterIP != "" {
		ips = []string{svc.Spec.ClusterIP}
	}
	return normalize(ips), nil // "None" (headless) does not parse and is dropped
}

// nodeIPs indexes a node by its addresses and by the first address of each of its pod CIDRs.
// Bridge-based CNIs (kindnet, flannel, the bridge plugin) give that address to the node's
// bridge, and the kubelet's health probes to pods come from it.
func nodeIPs(obj any) ([]string, error) {
	node, ok := obj.(*corev1.Node)
	if !ok {
		return nil, nil
	}
	var ips []string
	for _, a := range node.Status.Addresses {
		if a.Type == corev1.NodeInternalIP || a.Type == corev1.NodeExternalIP {
			ips = append(ips, a.Address)
		}
	}
	cidrs := node.Spec.PodCIDRs
	if len(cidrs) == 0 && node.Spec.PodCIDR != "" {
		cidrs = []string{node.Spec.PodCIDR}
	}
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			ips = append(ips, p.Masked().Addr().Next().String())
		}
	}
	return normalize(ips), nil
}

// trim keeps only the fields tcplens reads, before objects are stored in the informer caches.
func trim(obj any) (any, error) {
	switch o := obj.(type) {
	case *corev1.Pod:
		p := &corev1.Pod{
			ObjectMeta: trimMeta(o.ObjectMeta),
			Spec:       corev1.PodSpec{NodeName: o.Spec.NodeName, HostNetwork: o.Spec.HostNetwork},
			Status:     corev1.PodStatus{Phase: o.Status.Phase, PodIP: o.Status.PodIP, PodIPs: o.Status.PodIPs},
		}
		p.UID = o.UID
		p.OwnerReferences = o.OwnerReferences
		if h, ok := o.Labels["pod-template-hash"]; ok {
			p.Labels = map[string]string{"pod-template-hash": h}
		}
		if m, ok := o.Annotations[corev1.MirrorPodAnnotationKey]; ok {
			p.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: m}
		}
		return p, nil
	case *corev1.Service:
		return &corev1.Service{
			ObjectMeta: trimMeta(o.ObjectMeta),
			Spec:       corev1.ServiceSpec{ClusterIP: o.Spec.ClusterIP, ClusterIPs: o.Spec.ClusterIPs},
		}, nil
	case *corev1.Node:
		return &corev1.Node{
			ObjectMeta: trimMeta(o.ObjectMeta),
			Spec:       corev1.NodeSpec{PodCIDR: o.Spec.PodCIDR, PodCIDRs: o.Spec.PodCIDRs},
			Status:     corev1.NodeStatus{Addresses: o.Status.Addresses},
		}, nil
	default:
		return obj, nil // tombstones and anything else are stored as they are
	}
}

func trimMeta(m metav1.ObjectMeta) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: m.Name, Namespace: m.Namespace, ResourceVersion: m.ResourceVersion}
}
