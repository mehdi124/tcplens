# Security policy

tcplens runs with elevated kernel capabilities on every node, so we take security reports
seriously.

## Supported versions

Until v1.0, security fixes are released for the latest minor version only.

| Version | Supported |
| --- | --- |
| latest `v0.x` | ✅ |
| older | ❌ |

## Reporting a vulnerability

**Please do not open a public issue for security problems.**

Report privately through GitHub:
[Security → Report a vulnerability](https://github.com/mehdi124/tcplens/security/advisories/new).

Please include:

- the affected version or commit,
- your kernel version and environment,
- steps to reproduce, and
- the impact you expect.

You will get an acknowledgement within 3 working days. We will keep you updated while we work on a
fix and credit you in the release notes unless you prefer otherwise.

## Scope

In scope: the agent, its eBPF programs, the Helm chart and the published container images.
Examples: privilege escalation through the agent, reading data the design says is never read
(payloads), denial of service against the node through the agent.
