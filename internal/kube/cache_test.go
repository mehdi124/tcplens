package kube

import (
	"context"
	"net/netip"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

func pod(ns, name, uid, ip string, mutate ...func(*corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: ns, UID: types.UID(uid),
			Labels:      map[string]string{"pod-template-hash": "abc12", "app": "big-label-we-drop"},
			Annotations: map[string]string{"huge": "annotation"},
		},
		Spec:   corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{Name: "c", Image: "x"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip, PodIPs: []corev1.PodIP{{IP: ip}}},
	}
	for _, m := range mutate {
		m(p)
	}
	return p
}

func startCache(t *testing.T, objs ...runtime.Object) (*Cache, *fake.Clientset) {
	t.Helper()
	client := fake.NewClientset(objs...)
	c, err := NewCache(client, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); c.Shutdown() })
	c.Start(ctx)
	sctx, scancel := context.WithTimeout(ctx, 10*time.Second)
	defer scancel()
	if err := c.WaitForSync(sctx); err != nil {
		t.Fatal(err)
	}
	return c, client
}

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

func TestCacheLookups(t *testing.T) {
	web := pod("shop", "web-abc12-xyz", "uid-web", "10.0.0.5", func(p *corev1.Pod) {
		p.OwnerReferences = owned("ReplicaSet", "web-abc12")
	})
	hostNet := pod("kube-system", "proxy-1", "uid-proxy", "192.168.1.10", func(p *corev1.Pod) {
		p.Spec.HostNetwork = true
		p.OwnerReferences = owned("DaemonSet", "kube-proxy")
	})
	done := pod("shop", "job-1", "uid-done", "10.0.0.9", func(p *corev1.Pod) { p.Status.Phase = corev1.PodSucceeded })
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop"},
		Spec:       corev1.ServiceSpec{ClusterIP: "10.96.0.20", ClusterIPs: []string{"10.96.0.20", "fd00::20"}},
	}
	headless := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "shop"},
		Spec:       corev1.ServiceSpec{ClusterIP: "None", ClusterIPs: []string{"None"}},
	}
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
		Spec:       corev1.NodeSpec{PodCIDRs: []string{"10.244.1.0/24", "fd00:10:244:1::/64"}},
		Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
			{Type: corev1.NodeInternalIP, Address: "192.168.1.10"},
			{Type: corev1.NodeHostName, Address: "node-1"},
		}},
	}
	static := pod("kube-system", "kube-apiserver-node-1", "uid-mirror", "192.168.1.10", func(p *corev1.Pod) {
		p.Spec.HostNetwork = true
		p.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: "98791f8fb4ce5a7fae209aa426f07c2a"}
		p.OwnerReferences = owned("Node", "node-1")
	})
	c, client := startCache(t, web, hostNet, done, svc, headless, node, static)

	tests := []struct {
		ip   string
		want Workload
		ok   bool
	}{
		{"10.0.0.5", Workload{"shop", "web", KindDeployment}, true},
		{"::ffff:10.0.0.5", Workload{"shop", "web", KindDeployment}, true},
		{"10.96.0.20", Workload{"shop", "web", KindService}, true},
		{"fd00::20", Workload{"shop", "web", KindService}, true},
		{"192.168.1.10", Workload{"", "node-1", KindNode}, true}, // host network pod: the node
		{"10.0.0.9", Workload{}, false},                          // finished pod
		{"8.8.8.8", Workload{}, false},
	}
	for _, tt := range tests {
		got, ok := c.Peer(addr(tt.ip))
		if got != tt.want || ok != tt.ok {
			t.Errorf("Peer(%s) = %+v, %v; want %+v, %v", tt.ip, got, ok, tt.want, tt.ok)
		}
	}

	p, ok := c.PodByUID("uid-proxy")
	if !ok || WorkloadOf(p) != (Workload{"kube-system", "kube-proxy", KindDaemonSet}) {
		t.Errorf("PodByUID(uid-proxy) = %+v, %v", p, ok)
	}
	p, ok = c.PodByUID("98791f8fb4ce5a7fae209aa426f07c2a")
	if !ok || WorkloadOf(p) != (Workload{"kube-system", "kube-apiserver", KindStaticPod}) {
		t.Errorf("PodByUID(static pod hash) = %+v, %v", p, ok)
	}
	// Only the fields tcplens uses are stored.
	p, _ = c.PodByUID("uid-web")
	if len(p.Spec.Containers) != 0 || p.Labels["app"] != "" || p.Annotations["huge"] != "" {
		t.Errorf("pod not trimmed: %+v", p)
	}

	// Updates and deletes are followed.
	if err := client.CoreV1().Pods("shop").Delete(context.Background(), web.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	moved := pod("shop", "api-0", "uid-api", "10.0.0.5", func(p *corev1.Pod) {
		p.OwnerReferences = owned("StatefulSet", "api")
	})
	if _, err := client.CoreV1().Pods("shop").Create(context.Background(), moved, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := c.Peer(addr("10.0.0.5"))
		if got == (Workload{"shop", "api", KindStatefulSet}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Peer after IP reuse = %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestInCluster(t *testing.T) {
	env := map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}
	if !InCluster(func(k string) string { return env[k] }) || InCluster(func(string) string { return "" }) {
		t.Error("InCluster")
	}
}
