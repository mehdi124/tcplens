package metrics

import (
	"strconv"

	"github.com/mehdi124/tcplens/internal/collector"
)

// sideLabel is one label describing one end of a flow.
type sideLabel struct {
	name  string
	value func(collector.Side) string
}

// Schema selects the labels that describe the two ends of a flow.
type Schema struct {
	name   string
	local  []sideLabel
	remote []sideLabel
}

// Name returns the schema name, "standalone" or "kubernetes".
func (s Schema) Name() string { return s.name }

// Labels returns the names of the labels describing the local and the remote end of a flow.
func (s Schema) Labels() (local, remote []string) {
	for _, l := range s.local {
		local = append(local, l.name)
	}
	for _, l := range s.remote {
		remote = append(remote, l.name)
	}
	return local, remote
}

func addr(s collector.Side) string      { return s.Addr }
func namespace(s collector.Side) string { return s.Namespace }
func pod(s collector.Side) string       { return s.Pod }
func workload(s collector.Side) string  { return s.Workload }
func kind(s collector.Side) string      { return s.Kind }

var (
	// Standalone labels flows by IP address: local_addr and remote_addr.
	Standalone = Schema{
		name:   "standalone",
		local:  []sideLabel{{"local_addr", addr}},
		remote: []sideLabel{{"remote_addr", addr}},
	}
	// Kubernetes labels the local side by pod and the remote side by workload: local_namespace,
	// local_pod, local_workload, remote_namespace, remote_workload and remote_kind. Peers are
	// labeled by workload, not pod, to keep the number of series bounded.
	Kubernetes = Schema{
		name:   "kubernetes",
		local:  []sideLabel{{"local_namespace", namespace}, {"local_pod", pod}, {"local_workload", workload}},
		remote: []sideLabel{{"remote_namespace", namespace}, {"remote_workload", workload}, {"remote_kind", kind}},
	}
)

// flowLabels lists the label names of a flow metric.
type flowLabels struct {
	schema Schema
	noPort bool   // omit the port label
	role   bool   // export the role label
	detail string // name of the Labels.Detail label, or ""
}

func (f flowLabels) names() []string {
	var out []string
	for _, l := range f.schema.local {
		out = append(out, l.name)
	}
	for _, l := range f.schema.remote {
		out = append(out, l.name)
	}
	if !f.noPort {
		out = append(out, "port")
	}
	if f.role {
		out = append(out, "role")
	}
	if f.detail != "" {
		out = append(out, f.detail)
	}
	return out
}

func (f flowLabels) values(l collector.Labels) []string {
	out := make([]string, 0, len(f.schema.local)+len(f.schema.remote)+3)
	for _, s := range f.schema.local {
		out = append(out, s.value(l.Local))
	}
	for _, s := range f.schema.remote {
		out = append(out, s.value(l.Remote))
	}
	if !f.noPort {
		out = append(out, strconv.Itoa(int(l.Port)))
	}
	if f.role {
		out = append(out, string(l.Role))
	}
	if f.detail != "" {
		out = append(out, l.Detail)
	}
	return out
}
