#!/usr/bin/env bash
# End-to-end test of the agent in standalone mode against the running kernel.
#
# It starts the agent, injects packet loss on the loopback interface with tc netem, drives TCP
# traffic with iperf3 and checks that retransmits, connection counters, connect latency
# (including a refused connect), RTT and resets are exported, and that a scan of many addresses
# is bounded by the peer limit. Needs root, tc,
# iperf3 and curl. Usage: hack/e2e/standalone.sh [path/to/tcplens-agent]
set -euo pipefail

AGENT=${1:-bin/tcplens-agent}
PORT=${TCPLENS_E2E_PORT:-19890}
IPERF_PORT=${TCPLENS_E2E_IPERF_PORT:-15201}
REFUSED_PORT=${TCPLENS_E2E_REFUSED_PORT:-15999}
LOSS=${TCPLENS_E2E_LOSS:-20%}
MAX_PEERS=20
SCAN=500
BASE="http://127.0.0.1:${PORT}"
WORK=$(mktemp -d)
AGENT_PID=""
IPERF_PID=""

log() { printf '==> %s\n' "$*"; }
fail() {
	printf 'FAIL: %s\n' "$*" >&2
	if [[ -f "${WORK}/agent.log" ]]; then
		printf -- '--- agent log ---\n' >&2
		cat "${WORK}/agent.log" >&2
	fi
	exit 1
}

cleanup() {
	tc qdisc del dev lo root 2>/dev/null || true
	[[ -n "${IPERF_PID}" ]] && kill "${IPERF_PID}" 2>/dev/null || true
	[[ -n "${AGENT_PID}" ]] && kill "${AGENT_PID}" 2>/dev/null || true
	rm -rf "${WORK}"
}
trap cleanup EXIT

[[ ${EUID} -eq 0 ]] || fail "must run as root"
for bin in tc iperf3 curl; do
	command -v "${bin}" >/dev/null || fail "${bin} is not installed"
done
[[ -x "${AGENT}" ]] || fail "agent binary ${AGENT} not found; run make build first"

# scrape prints /metrics. Checks grep its output from a variable: piping curl into grep -q
# fails under pipefail when grep exits before curl has written everything.
scrape() {
	curl -sf "${BASE}/metrics"
}

retransmits() {
	local m
	m=$(scrape) || fail "scrape failed"
	awk '/^tcplens_tcp_retransmits_total\{/ { s += $NF } END { print s + 0 }' <<<"${m}"
}

wait_for() {
	local what=$1 url=$2
	for _ in $(seq 1 50); do
		curl -sf "${url}" >/dev/null && return 0
		sleep 0.2
	done
	fail "${what} did not respond at ${url}"
}

log "starting ${AGENT}"
"${AGENT}" --listen-address "127.0.0.1:${PORT}" --collect-interval 1s --max-peers "${MAX_PEERS}" >"${WORK}/agent.log" 2>&1 &
AGENT_PID=$!
wait_for "readiness" "${BASE}/readyz"
grep -q '"mode":"standalone"' "${WORK}/agent.log" || fail "agent did not start in standalone mode"
curl -sf "${BASE}/healthz" >/dev/null || fail "/healthz failed"
grep -q '^tcplens_agent_bpf_program_info{' <<<"$(scrape)" || fail "program info metric missing"

before=$(retransmits)
log "retransmits before traffic: ${before}"

log "adding ${LOSS} packet loss on lo and sending traffic"
tc qdisc add dev lo root netem loss "${LOSS}"
iperf3 -s -p "${IPERF_PORT}" >/dev/null 2>&1 &
IPERF_PID=$!
sleep 1
iperf3 -c 127.0.0.1 -p "${IPERF_PORT}" -t 3 -b 50M >/dev/null 2>&1 || true
tc qdisc del dev lo root

sleep 2 # let at least one collection run
after=$(retransmits)
log "retransmits after traffic: ${after}"
(( after > before )) || fail "tcplens_tcp_retransmits_total did not increase (${before} -> ${after})"
metrics=$(scrape)
grep -q "^tcplens_tcp_retransmits_total{.*port=\"${IPERF_PORT}\"" <<<"${metrics}" ||
	fail "no series for the iperf3 port ${IPERF_PORT}"
grep -q '^tcplens_agent_collect_errors_total 0' <<<"${metrics}" || fail "collection errors reported"

log "checking connection metrics"
# A port nobody listens on: the connect is refused. Also over IPv6 when loopback has ::1.
curl -s --max-time 2 "http://127.0.0.1:${REFUSED_PORT}/" >/dev/null 2>&1 || true
HAVE_IPV6=false
if ip -6 addr show dev lo 2>/dev/null | grep -q '::1'; then
	HAVE_IPV6=true
	curl -s --max-time 2 "http://[::1]:${REFUSED_PORT}/" >/dev/null 2>&1 || true
fi
sleep 2
metrics=$(scrape)
grep -q "^tcplens_tcp_connections_opened_total{.*port=\"${IPERF_PORT}\",.*role=\"client\"" <<<"${metrics}" ||
	fail "no client connections opened to port ${IPERF_PORT}"
grep -q "^tcplens_tcp_connections_opened_total{.*port=\"${IPERF_PORT}\",.*role=\"server\"" <<<"${metrics}" ||
	fail "no server connections opened on port ${IPERF_PORT}"
grep -q "^tcplens_tcp_connections_closed_total{.*port=\"${IPERF_PORT}\"" <<<"${metrics}" ||
	fail "no connections closed on port ${IPERF_PORT}"
grep -q "^tcplens_tcp_connect_duration_seconds_count{.*port=\"${IPERF_PORT}\",.*result=\"ok\"" <<<"${metrics}" ||
	fail "no successful connect latency for port ${IPERF_PORT}"
grep -q "^tcplens_tcp_connect_duration_seconds_count{.*port=\"${REFUSED_PORT}\",.*result=\"refused\"" <<<"${metrics}" ||
	fail "refused connect to port ${REFUSED_PORT} not counted"
if [[ "${HAVE_IPV6}" == true ]]; then
	grep -q "^tcplens_tcp_connect_duration_seconds_count{local_addr=\"::1\",port=\"${REFUSED_PORT}\",remote_addr=\"::1\",result=\"refused\"" <<<"${metrics}" ||
		fail "refused IPv6 connect to [::1]:${REFUSED_PORT} not counted"
fi
grep -q "^tcplens_tcp_rtt_seconds_count{.*port=\"${IPERF_PORT}\"" <<<"${metrics}" ||
	fail "no RTT samples for port ${IPERF_PORT}"
grep -q "^tcplens_tcp_resets_total{direction=\"received\",.*port=\"${REFUSED_PORT}\"" <<<"${metrics}" ||
	fail "reset from the refused connect to port ${REFUSED_PORT} not counted"
# Drop reasons need Linux 5.17; on older kernels the agent disables the feature with a warning.
if grep -q '"feature":"drops"' "${WORK}/agent.log"; then
	log "drops disabled on this kernel, not checked"
else
	grep -q '^tcplens_tcp_drops_total{local_addr="127.0.0.1",reason="no_socket",remote_addr="127.0.0.1"}' <<<"${metrics}" ||
		fail "SYN of the refused connect not counted as a no_socket drop"
fi

log "scanning ${SCAN} loopback addresses with a limit of ${MAX_PEERS} peers"
for i in $(seq 1 "${SCAN}"); do
	(exec 3<>"/dev/tcp/127.0.$((i / 250 + 1)).$((i % 250 + 1))/${REFUSED_PORT}") 2>/dev/null || true
done
sleep 2
metrics=$(scrape)
peers=$(grep '^tcplens_tcp_connect_duration_seconds_count{local_addr="127.0.0.1",' <<<"${metrics}" |
	grep -o 'remote_addr="[^"]*"' | sort -u | wc -l)
log "remote_addr values for 127.0.0.1: ${peers}"
(( peers <= MAX_PEERS + 1 )) || fail "${peers} peers exported, want at most ${MAX_PEERS} plus other"
grep -q "^tcplens_tcp_connect_duration_seconds_count{local_addr=\"127.0.0.1\",port=\"${REFUSED_PORT}\",remote_addr=\"other\",result=\"refused\"}" <<<"${metrics}" ||
	fail "scan beyond the peer limit not counted as other"

log "stopping agent"
kill -TERM "${AGENT_PID}"
wait "${AGENT_PID}" || fail "agent exited with an error"
AGENT_PID=""
grep -q '"shutting down"' "${WORK}/agent.log" || fail "agent did not shut down cleanly"

log "PASS"
