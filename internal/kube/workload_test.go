package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func owned(kind, name string) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{Kind: kind, Name: name, Controller: &yes}}
}

func TestWorkloadOf(t *testing.T) {
	tests := []struct {
		name string
		pod  corev1.Pod
		want Workload
	}{
		{"deployment", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "web-7d9f8b6c5-x2x4z", Namespace: "shop",
			Labels:          map[string]string{"pod-template-hash": "7d9f8b6c5"},
			OwnerReferences: owned("ReplicaSet", "web-7d9f8b6c5"),
		}}, Workload{"shop", "web", KindDeployment}},
		{"bare replicaset", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "rs-abcde", Namespace: "a", OwnerReferences: owned("ReplicaSet", "rs"),
		}}, Workload{"a", "rs", KindReplicaSet}},
		{"statefulset", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "db-0", Namespace: "a", OwnerReferences: owned("StatefulSet", "db"),
		}}, Workload{"a", "db", KindStatefulSet}},
		{"daemonset", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "agent-x1", Namespace: "a", OwnerReferences: owned("DaemonSet", "agent"),
		}}, Workload{"a", "agent", KindDaemonSet}},
		{"cronjob", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "backup-29012345-abcde", Namespace: "a", OwnerReferences: owned("Job", "backup-29012345"),
		}}, Workload{"a", "backup", KindCronJob}},
		{"job", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "migrate-abcde", Namespace: "a", OwnerReferences: owned("Job", "migrate"),
		}}, Workload{"a", "migrate", KindJob}},
		{"custom controller", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "x-1", Namespace: "a", OwnerReferences: owned("Rollout", "x"),
		}}, Workload{"a", "x", "rollout"}},
		{"static pod", corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "kube-apiserver-node-1", Namespace: "kube-system", OwnerReferences: owned("Node", "node-1")},
			Spec:       corev1.PodSpec{NodeName: "node-1"},
		}, Workload{"kube-system", "kube-apiserver", KindStaticPod}},
		{"static pod without owner", corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name: "etcd-node-1", Namespace: "kube-system",
				Annotations: map[string]string{corev1.MirrorPodAnnotationKey: "x"},
			},
			Spec: corev1.PodSpec{NodeName: "node-1"},
		}, Workload{"kube-system", "etcd", KindStaticPod}},
		{"bare pod", corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "debug", Namespace: "a"}},
			Workload{"a", "debug", KindPod}},
		{"non-controller owner", corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "p", Namespace: "a", OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "s"}},
		}}, Workload{"a", "s", KindStatefulSet}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := WorkloadOf(&tt.pod); got != tt.want {
				t.Errorf("WorkloadOf = %+v, want %+v", got, tt.want)
			}
		})
	}
}
