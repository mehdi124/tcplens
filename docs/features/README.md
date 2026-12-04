# Features

Each feature has one page here describing what it measures, which kernel hook it uses, the metrics
it exports, example PromQL queries and known limits.

| Feature | Metric | Kernel hook |
| --- | --- | --- |
| [TCP retransmits](./retransmits.md) | `tcplens_tcp_retransmits_total` | `tcp:tcp_retransmit_skb` (`tp_btf`) |

Pages are added as features land.
