#!/usr/bin/env bash
# Overhead benchmark: generates load at a fixed rate without and with the agent, and reports
# what the agent costs: user-space CPU, in-kernel BPF time, memory and the effect on the load
# itself. Needs Linux and root.
#
#   test/bench/run.sh <tcplens-agent> <load> [rate] [duration-seconds]
#
# MODE=tcp (default) opens TCP connections; MODE=dns sends DNS queries over UDP. AGENT_ARGS adds
# agent flags, for example AGENT_ARGS=--dns.
#
# Results are printed as a Markdown table and saved under test/bench/results/.
set -euo pipefail

AGENT=${1:?usage: run.sh <tcplens-agent> <load> [rate] [duration-seconds]}
LOAD=${2:?usage: run.sh <tcplens-agent> <load> [rate] [duration-seconds]}
RATE=${3:-10000}
DURATION=${4:-30}
PORT=19890
MODE=${MODE:-tcp}
AGENT_ARGS=${AGENT_ARGS:-}
if [[ ${MODE} == dns ]]; then unit="queries"; what="DNS query"; else unit="connections"; what="Connect"; fi
RESULTS=${RESULTS:-$(dirname "$0")/results}

log() { echo "--- $*" >&2; }
json_field() { sed -n "s/.*\"$2\":\([0-9.e+-]*\).*/\1/p" <<<"$1"; }

# CPU time of a process in clock ticks (utime + stime).
cpu_ticks() { awk '{ print $14 + $15 }' "/proc/$1/stat"; }

# Total run time in ns of the BPF programs a process holds open. Needs kernel.bpf_stats_enabled.
bpf_ns() {
	local total=0 fd
	for fd in /proc/"$1"/fd/*; do
		[[ $(readlink "${fd}" 2>/dev/null) == "anon_inode:bpf-prog" ]] || continue
		total=$((total + $(awk '/^run_time_ns:/ { print $2 }' "/proc/$1/fdinfo/${fd##*/}")))
	done
	echo "${total}"
}

status_kb() { awk -v k="$2:" '$1 == k { print $2 }' "/proc/$1/status"; }

[[ $(id -u) == 0 ]] || { echo "run as root" >&2; exit 1; }
mkdir -p "${RESULTS}"
ulimit -n 65536

old_stats=$(sysctl -n kernel.bpf_stats_enabled)
old_range=$(sysctl -n net.ipv4.ip_local_port_range)
cleanup() {
	[[ -n ${agent_pid:-} ]] && kill "${agent_pid}" 2>/dev/null && wait "${agent_pid}" 2>/dev/null || true
	sysctl -qw kernel.bpf_stats_enabled="${old_stats}"
	sysctl -qw net.ipv4.ip_local_port_range="${old_range}"
}
trap cleanup EXIT
sysctl -qw kernel.bpf_stats_enabled=1
sysctl -qw net.ipv4.ip_local_port_range="10000 65000"

log "baseline: ${RATE} ${unit}/s for ${DURATION}s without the agent"
base=$("${LOAD}" -mode "${MODE}" -rate "${RATE}" -duration "${DURATION}s")
sleep 2

log "starting the agent"
# shellcheck disable=SC2086 # AGENT_ARGS holds several flags
"${AGENT}" --listen-address ":${PORT}" --kubernetes=false --log-level warn ${AGENT_ARGS} &
agent_pid=$!
for _ in $(seq 50); do
	curl -sf "localhost:${PORT}/readyz" >/dev/null && break
	sleep 0.2
done
curl -sf "localhost:${PORT}/readyz" >/dev/null || { echo "agent not ready" >&2; exit 1; }

cpu0=$(cpu_ticks "${agent_pid}")
bpf0=$(bpf_ns "${agent_pid}")
t0=$(date +%s.%N)
log "with the agent (${AGENT_ARGS:-default flags}): ${RATE} ${unit}/s for ${DURATION}s"
with=$("${LOAD}" -mode "${MODE}" -rate "${RATE}" -duration "${DURATION}s")
t1=$(date +%s.%N)
cpu1=$(cpu_ticks "${agent_pid}")
bpf1=$(bpf_ns "${agent_pid}")
sleep 6 # one more collection, then read memory and series
series=$(curl -sf "localhost:${PORT}/metrics" | grep -cE '^tcplens_(tcp|dns)_')
rss_kb=$(status_kb "${agent_pid}" VmRSS)
hwm_kb=$(status_kb "${agent_pid}" VmHWM)

hz=$(getconf CLK_TCK)
read -r agent_cpu bpf_cpu < <(awk -v c0="${cpu0}" -v c1="${cpu1}" -v b0="${bpf0}" -v b1="${bpf1}" \
	-v t0="${t0}" -v t1="${t1}" -v hz="${hz}" 'BEGIN {
		d = t1 - t0
		printf "%.2f %.2f\n", (c1 - c0) / hz / d * 100, (b1 - b0) / 1e9 / d * 100
	}')

base_rate=$(json_field "${base}" rate)
with_rate=$(json_field "${with}" rate)
base_p99=$(json_field "${base}" connect_p99_us)
with_p99=$(json_field "${with}" connect_p99_us)
base_p50=$(json_field "${base}" connect_p50_us)
with_p50=$(json_field "${with}" connect_p50_us)

stamp=$(date -u +%Y%m%dT%H%M%SZ)
out="${RESULTS}/${stamp}.md"
{
	echo "Kernel $(uname -r), $(nproc) CPUs, ${RATE} ${unit}/s for ${DURATION}s over loopback, agent flags: ${AGENT_ARGS:-none}."
	echo
	echo "| | Without agent | With agent |"
	echo "| --- | --- | --- |"
	printf "| %s/s reached | %.0f | %.0f |\n" "${unit^}" "${base_rate}" "${with_rate}"
	printf "| %s p50 | %.0f µs | %.0f µs |\n" "${what}" "${base_p50}" "${with_p50}"
	printf "| %s p99 | %.0f µs | %.0f µs |\n" "${what}" "${base_p99}" "${with_p99}"
	printf "| Failed requests | %.0f | %.0f |\n" "$(json_field "${base}" errors)" "$(json_field "${with}" errors)"
	echo
	echo "| Agent cost | Value | Budget |"
	echo "| --- | --- | --- |"
	echo "| User-space CPU | ${agent_cpu}% of one core | < 1% |"
	echo "| In-kernel BPF time | ${bpf_cpu}% of one core | |"
	echo "| Resident memory (now / peak) | $((rss_kb / 1024)) / $((hwm_kb / 1024)) MiB | < 100 MiB |"
	echo "| Exported flow series | ${series} | |"
} | tee "${out}"
log "saved ${out}"
