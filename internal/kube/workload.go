package kube

import (
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Workload kinds used in labels.
const (
	KindDeployment  = "deployment"
	KindReplicaSet  = "replicaset"
	KindStatefulSet = "statefulset"
	KindDaemonSet   = "daemonset"
	KindJob         = "job"
	KindCronJob     = "cronjob"
	KindStaticPod   = "static"
	KindPod         = "pod"
	KindService     = "service"
	KindNode        = "node"
)

// Workload is the controller that owns a pod.
type Workload struct {
	Namespace string
	Name      string
	Kind      string
}

// cronJobName matches a Job created by a CronJob: the CronJob name followed by the scheduled
// time in minutes since the epoch.
var cronJobName = regexp.MustCompile(`^(.+)-(\d{8,})$`)

// WorkloadOf returns the workload that owns a pod, from its owner references and labels only,
// so no ReplicaSet or Job objects have to be watched:
//
//   - a ReplicaSet named <name>-<pod-template-hash> belongs to the Deployment <name>; the
//     Deployment controller builds ReplicaSet names exactly this way
//   - a Job named <name>-<8+ digits> belongs to the CronJob <name>
//   - a static pod (owned by its Node) is named after the manifest, without the node suffix
//   - a pod without owner is its own workload
func WorkloadOf(pod *corev1.Pod) Workload {
	w := Workload{Namespace: pod.Namespace, Name: pod.Name, Kind: KindPod}
	ref := controllerRef(pod.OwnerReferences)
	if ref == nil {
		if _, mirror := pod.Annotations[corev1.MirrorPodAnnotationKey]; mirror {
			w.Name, w.Kind = staticName(pod), KindStaticPod
		}
		return w
	}
	switch ref.Kind {
	case "ReplicaSet":
		if hash := pod.Labels["pod-template-hash"]; hash != "" && strings.HasSuffix(ref.Name, "-"+hash) {
			w.Name, w.Kind = strings.TrimSuffix(ref.Name, "-"+hash), KindDeployment
		} else {
			w.Name, w.Kind = ref.Name, KindReplicaSet
		}
	case "Job":
		if m := cronJobName.FindStringSubmatch(ref.Name); m != nil {
			w.Name, w.Kind = m[1], KindCronJob
		} else {
			w.Name, w.Kind = ref.Name, KindJob
		}
	case "Node":
		w.Name, w.Kind = staticName(pod), KindStaticPod
	default:
		w.Name, w.Kind = ref.Name, strings.ToLower(ref.Kind)
	}
	return w
}

func controllerRef(refs []metav1.OwnerReference) *metav1.OwnerReference {
	for i := range refs {
		if refs[i].Controller != nil && *refs[i].Controller {
			return &refs[i]
		}
	}
	if len(refs) > 0 {
		return &refs[0]
	}
	return nil
}

// staticName strips the "-<node>" suffix the kubelet adds to static pod names.
func staticName(pod *corev1.Pod) string {
	if pod.Spec.NodeName != "" {
		if name, ok := strings.CutSuffix(pod.Name, "-"+pod.Spec.NodeName); ok && name != "" {
			return name
		}
	}
	return pod.Name
}
