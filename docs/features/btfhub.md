# Kernels without BTF

tcplens relocates its eBPF programs against the running kernel's type information (BTF), which
kernels built with `CONFIG_DEBUG_INFO_BTF=y` publish at `/sys/kernel/btf/vmlinux`. Most current
distributions do ([compatibility](../compatibility.md)). For kernels that do not, such as the
5.4 kernels of Ubuntu 20.04 (GA) and Amazon Linux 2, the agent can read the same information
from a file: [BTFHub](https://github.com/aquasecurity/btfhub) publishes one for most released
distribution kernels.

## What changes

| | Kernel with BTF | Kernel without BTF, with a BTF file |
| --- | --- | --- |
| Kernel | 5.8+ | 5.4+ |
| Hooks | `tp_btf`, `fentry` fallback | `raw_tp` (the same tracepoints, untyped arguments) |
| Metrics | All | All except [drops](./drops.md), which need 5.17 and `tp_btf` |
| Capabilities | `CAP_BPF`, `CAP_PERFMON`, `CAP_SYS_RESOURCE` | `CAP_SYS_ADMIN` too on kernels before 5.8, which have no `CAP_BPF` |

`tp_btf` and `fentry` need BTF loaded into the kernel itself; a file only describes the types,
so the agent uses raw tracepoints. They attach to the same tracepoints and count the same
events. On kernels before 5.5 the programs read kernel memory with `bpf_probe_read` instead of
`bpf_probe_read_kernel`; the agent patches the calls at load time.

The agent also finds, without any flag, a `vmlinux` with debug information in `/boot` or
`/lib/modules/<release>/` on the node; that is rarely installed.

## Get the BTF file

On the node, find the kernel release and distribution:

```bash
uname -r                     # 5.4.0-216-generic
. /etc/os-release; echo "$ID $VERSION_ID $(uname -m)"   # ubuntu 20.04 x86_64
```

Download the matching file from the
[btfhub-archive](https://github.com/aquasecurity/btfhub-archive) and unpack it to
`<release>.btf`:

```bash
release=$(uname -r)
curl -fsSLO "https://github.com/aquasecurity/btfhub-archive/raw/main/ubuntu/20.04/x86_64/${release}.btf.tar.xz"
sudo mkdir -p /var/lib/tcplens/btf
sudo tar -xJf "${release}.btf.tar.xz" -C /var/lib/tcplens/btf   # writes ${release}.btf
```

Put the files for every kernel your nodes run in one directory, for example in the node image
or with a bootstrap script; the agent picks `<uname -r>.btf`.

## Run with it

Single host:

```bash
sudo ./bin/tcplens-agent --kernel-btf /var/lib/tcplens/btf
```

Helm: mount the node directory and give the agent `CAP_SYS_ADMIN` on kernels before 5.8:

```yaml
agent:
  kernelBTFHostPath: /var/lib/tcplens/btf
securityContext:
  capabilities:
    drop: [ALL]
    add: [BPF, PERFMON, SYS_RESOURCE, SYS_ADMIN]
```

`--kernel-btf` takes a file or a directory. The agent logs the file it used, and
`tcplens_agent_bpf_program_info{attach_type="raw_tp"}` shows the hooks it attached.

## Limits

- A BTF file must match the running kernel exactly. A wrong file makes the programs read the
  wrong fields; the agent cannot tell.
- Pods are matched by cgroup v2. Ubuntu 20.04 and Amazon Linux 2 default to cgroup v1, where
  tcplens finds pods by IP only ([compatibility](../compatibility.md#kubernetes)).
- Kernels before 5.4 are not supported.
