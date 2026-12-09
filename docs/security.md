# Security

An agent that loads eBPF programs on every node deserves scrutiny. This page lists what tcplens
can access, what it collects and how to verify what you run. To report a vulnerability, see
[SECURITY.md](../SECURITY.md).

## In short

- **Observes, never changes.** The eBPF programs are tracing programs attached to TCP
  tracepoints. They cannot drop, modify or redirect packets, and they do not touch application
  memory. The one exception is the optional [XDP filter](#xdp-filter), off unless configured.
- **No payloads.** Only connection metadata leaves the kernel: addresses, ports, the cgroup id
  of the socket, TCP state and counters. Not one byte of data sent over a connection is read;
  for dropped packets without a socket, only the IP header is read. The opt-in
  [DNS latency](./features/dns.md) feature also reads the first four bytes of DNS messages
  (transaction id and flags), never names or answers.
- **Not privileged.** Three capabilities, read-only root file system, RuntimeDefault seccomp,
  no host network, no host PID namespace.
- **Read-only Kubernetes access.** `get`, `list` and `watch` on pods, Services and nodes. No
  Secrets, no ConfigMaps, no writes.

## Capabilities

The container drops every capability and adds back three:

| Capability | Why |
| --- | --- |
| `CAP_BPF` | Create BPF maps and load BPF programs |
| `CAP_PERFMON` | Load tracing programs (BTF tracepoints, fentry) and read the kernel's socket structures from them |
| `CAP_SYS_RESOURCE` | Raise the locked-memory limit for BPF maps on kernels before 5.11, which charge maps to `RLIMIT_MEMLOCK` |

`CAP_SYS_ADMIN` is not needed: kernels since 5.8 split BPF permissions out of it, which is why
5.8 is the minimum version without it. On older kernels, supported with a
[BTF file](./features/btfhub.md), the agent needs `CAP_SYS_ADMIN` as well. The process runs as user 0 inside the container because
Kubernetes only grants added capabilities to root processes; with every other capability
dropped, that root cannot change file ownership, mount file systems, load kernel modules or
trace other processes.

| Setting | Value |
| --- | --- |
| `privileged` | `false` |
| `allowPrivilegeEscalation` | `false` |
| `readOnlyRootFilesystem` | `true` |
| `seccompProfile` | `RuntimeDefault` |
| `hostNetwork`, `hostPID`, `hostIPC` | not set |
| Host mounts | `/sys/fs/cgroup`, read-only |

The cgroup mount is used to map each socket's cgroup id to a pod UID by walking directory names
and inode numbers. No file inside the cgroups is read.

These settings exceed the `baseline` [Pod Security Standard](https://kubernetes.io/docs/concepts/security/pod-security-standards/),
which allows neither `CAP_BPF` nor `hostPath`, so the agent's namespace needs the `privileged`
level ([how](./installation.md#pod-security-admission)). Keep that namespace for tcplens only.

## XDP filter

The optional [XDP packet filter](./features/xdp.md) is the only part of tcplens that drops
packets. It is off unless `--xdp-interfaces` names interfaces. When the chart enables it, the
agent runs with:

| Change | Why |
| --- | --- |
| `CAP_NET_ADMIN` added | Attaching XDP programs to interfaces |
| `hostNetwork: true` | The node's interfaces are only visible from its network namespace; the agent can then also open sockets on the node's addresses |

The chart starts it in dry-run mode. Its rules come from a ConfigMap the agent can only read;
whoever can edit that ConfigMap decides which sources the nodes drop, so restrict write access
to the agent's namespace accordingly.

## Kubernetes RBAC

The chart creates one ClusterRole:

```yaml
rules:
  - apiGroups: [""]
    resources: ["pods", "services", "nodes"]
    verbs: ["get", "list", "watch"]
```

The informers keep only what labeling needs (names, namespaces, owner references, addresses,
pod UIDs and the mirror pod annotation) and discard the rest of each object, such as
environment variables and annotations, as it arrives.

The [`kubectl tcplens top`](./features/top.md#permissions) plugin runs with the permissions of
whoever runs it: it needs `list` on pods and `get` on `pods/proxy` in the agent namespace.

## What is collected

Kernel maps hold one entry per flow, keyed by:

- local and remote IP address and port
- cgroup id of the socket
- a flow tag (TCP state, connect result, reset direction, drop reason or DNS response code)

With `--dns`, pending DNS requests are also kept by client and server address, client port and
DNS transaction id, for at most a few seconds, to match responses to queries.

and valued by counters and log2 histogram buckets. The agent turns them into the metrics on the
[feature pages](./features/), labeled in Kubernetes mode by namespace, pod, workload, peer and
port. In standalone mode the labels are IP addresses.

Not collected: payloads, HTTP paths or headers, DNS names, process names or command lines, user
names, packet captures.

## The metrics endpoint

`/metrics` on port 9890 is plain HTTP without authentication, like most Prometheus exporters.
It reveals pod and workload names, which workloads talk to which, and the external addresses
they connect to. Limit who can reach it, for example with a NetworkPolicy that only admits your
Prometheus:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: tcplens-metrics
  namespace: tcplens
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: tcplens
  policyTypes: [Ingress]
  ingress:
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: monitoring
      ports:
        - port: 9890
```

**OTLP export** (off by default) is the only connection the agent opens besides the
Kubernetes API: it pushes the same metrics to the collector you configure. Use TLS (an `https://`
endpoint, or a `host:port` without `--otlp-insecure`) when the collector is outside the node's
trusted network, and keep authorization headers in a Secret (`otlp.headersSecret`).

The kubelet's liveness and readiness probes come from the node and are not affected by most
CNIs' enforcement of this policy. `/debug/pprof/` is off by default; leave it off in production.

## Supply chain

- The image is built `FROM gcr.io/distroless/static-debian12`: one static Go binary, no shell,
  no package manager.
- The binary is built with `CGO_ENABLED=0` and `-trimpath`. The eBPF object is compiled from
  [`bpf/`](../bpf/), committed and embedded in the binary; CI recompiles it from source and
  runs the kernel tests against it.
- Releases are built by GitHub Actions from a tag, never on a workstation.
- Every release has SBOMs (SPDX) for the archives and the image, and SLSA build provenance for
  the image.

### Verifying releases

Images are signed by digest with cosign keyless signing, using the identity of the release
workflow:

```bash
cosign verify ghcr.io/mehdi124/tcplens:v0.1.0 \
  --certificate-identity-regexp '^https://github.com/mehdi124/tcplens/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Binary archives are covered by `checksums.txt`, which is signed the same way:

```bash
cosign verify-blob checksums.txt \
  --certificate checksums.txt.pem --signature checksums.txt.sig \
  --certificate-identity-regexp '^https://github.com/mehdi124/tcplens/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt
```

To admit only signed images, use a policy controller such as Sigstore policy-controller or
Kyverno with the same identity.
