#!/usr/bin/env bash
# Tests for deploy/gluetun/update-jackui-port.sh (#365): a 401 (token mismatch)
# or 503 (token not configured in jackui) must stop at once instead of burning
# 18 retries; connection errors and other 5xx keep retrying while jackui
# restarts. `wget` is a stub on PATH that replays busybox and GNU wget output,
# so nothing touches the network. When python3 is available, a second leg runs
# the script against a real HTTP server with the real wget (and busybox wget).
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly SCRIPT_DIR
readonly REFRESH="${SCRIPT_DIR}/../deploy/gluetun/update-jackui-port.sh"

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

work="$(mktemp -d)"
server_pid=""
cleanup() {
	if [[ -n "${server_pid}" ]]; then
		kill "${server_pid}" 2>/dev/null || true
	fi
	rm -rf "${work}"
}
trap cleanup EXIT

# Stub wget: each call consumes the next outcome from ${STUB_SEQ} (one per
# line; the last one repeats) and counts itself in ${STUB_CALLS}.
mkdir -p "${work}/stub"
cat >"${work}/stub/wget" <<'STUB'
#!/usr/bin/env bash
n=$(($(cat "${STUB_CALLS}" 2>/dev/null || echo 0) + 1))
echo "${n}" >"${STUB_CALLS}"
outcome="$(sed -n "${n}p" "${STUB_SEQ}")"
[[ -n "${outcome}" ]] || outcome="$(tail -n 1 "${STUB_SEQ}")"
case "${outcome}" in
ok) echo '{"changed":false,"port":51413}' ;;
busybox-401)
	echo '  HTTP/1.1 401 Unauthorized' >&2
	echo 'wget: server returned error: HTTP/1.1 401 Unauthorized' >&2
	exit 1 ;;
gnu-401-silent) exit 6 ;;
busybox-503)
	echo 'wget: server returned error: HTTP/1.1 503 Service Unavailable' >&2
	exit 1 ;;
gnu-404)
	printf '  HTTP/1.1 404 Not Found\n  Content-Type: text/plain\n' >&2
	exit 8 ;;
busybox-502)
	echo 'wget: server returned error: HTTP/1.1 502 Bad Gateway' >&2
	exit 1 ;;
conn)
	echo "wget: can't connect to remote host (127.0.0.1): Connection refused" >&2
	exit 1 ;;
*) echo "unknown stub outcome ${outcome}" >&2; exit 99 ;;
esac
STUB
chmod +x "${work}/stub/wget"

# run_case NAME WANT_RC WANT_CALLS OUTCOME... — runs the script with the stub.
run_case() {
	local name="$1" want_rc="$2" want_calls="$3" rc=0
	shift 3
	printf '%s\n' "$@" >"${work}/seq"
	rm -f "${work}/calls"
	PATH="${work}/stub:${PATH}" STUB_SEQ="${work}/seq" STUB_CALLS="${work}/calls" \
		JACKUI_CONTROL_TOKEN=secret JACKUI_REFRESH_RETRIES=5 JACKUI_REFRESH_DELAY=0 \
		sh "${REFRESH}" >"${work}/out" 2>&1 || rc=$?
	local calls
	calls="$(cat "${work}/calls" 2>/dev/null || echo 0)"
	[[ "${rc}" == "${want_rc}" ]] || fail "${name}: exit ${rc}, want ${want_rc}; output: $(cat "${work}/out")"
	[[ "${calls}" == "${want_calls}" ]] || fail "${name}: ${calls} wget calls, want ${want_calls}"
}

expect_output() {
	grep -q -- "$1" "${work}/out" || fail "output lacks '$1': $(cat "${work}/out")"
}

# Regression for #365: a 401 used to be retried MAX_RETRIES times.
run_case 'busybox 401 stops at once' 2 1 busybox-401
expect_output 'differs between gluetun and jackui'
run_case 'GNU silent auth failure stops at once' 2 1 gnu-401-silent
run_case 'busybox 503 stops at once' 3 1 busybox-503
expect_output 'set JACKUI_CONTROL_TOKEN in jackui'
run_case 'other 4xx stops at once' 4 1 gnu-404
expect_output 'HTTP 404'

# Transient failures keep retrying until jackui answers.
run_case 'connection refused then ok' 0 3 conn conn ok
expect_output 'jackui peer-port refresh: {"changed":false'
expect_output 'unavailable (attempt 1/5)'
run_case '502 while restarting then ok' 0 2 busybox-502 ok
expect_output 'answered HTTP 502'
run_case 'restart then token mismatch stops' 2 2 conn busybox-401
run_case 'never reachable exhausts retries' 1 5 conn
expect_output 'after 5 attempts'

# Without a writable temp dir the refresh still works (status unknown).
run_case_tmp() {
	local rc=0
	printf '%s\n' "$@" >"${work}/seq"
	rm -f "${work}/calls"
	PATH="${work}/stub:${PATH}" STUB_SEQ="${work}/seq" STUB_CALLS="${work}/calls" TMPDIR=/nonexistent/tmp \
		JACKUI_CONTROL_TOKEN=secret JACKUI_REFRESH_RETRIES=2 JACKUI_REFRESH_DELAY=0 \
		sh "${REFRESH}" >"${work}/out" 2>&1 || rc=$?
	echo "${rc}"
}
[[ "$(run_case_tmp conn ok)" == 0 ]] || fail "no temp dir: refresh failed: $(cat "${work}/out")"

# No token on the gluetun side: nothing to do, wget never runs.
printf 'ok\n' >"${work}/seq"
rm -f "${work}/calls"
PATH="${work}/stub:${PATH}" STUB_SEQ="${work}/seq" STUB_CALLS="${work}/calls" \
	JACKUI_CONTROL_TOKEN='' sh "${REFRESH}" >"${work}/out" 2>&1 || fail 'unset token must exit 0'
[[ ! -e "${work}/calls" ]] || fail 'unset token must not call wget'

# Real-server leg: the parsing must match what real wget binaries print.
if ! command -v python3 >/dev/null; then
	echo 'gluetun-port-refresh tests: python3 missing, real-server leg skipped'
	echo 'gluetun-port-refresh tests: PASS'
	exit 0
fi
cat >"${work}/server.py" <<'PY'
import http.server, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        code = {"/ok": 200, "/denied": 401, "/unset": 503}.get(self.path, 404)
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"changed":false}')
    def log_message(self, *args):
        pass
srv = http.server.HTTPServer(("127.0.0.1", 0), H)
print(srv.server_address[1], flush=True)
srv.serve_forever()
PY
python3 "${work}/server.py" >"${work}/port" &
server_pid=$!
for _ in $(seq 50); do
	[[ -s "${work}/port" ]] && break
	sleep 0.1
done
port="$(cat "${work}/port")"
[[ -n "${port}" ]] || fail 'test HTTP server did not start'

flavours=()
command -v wget >/dev/null && flavours+=(system)
command -v busybox >/dev/null && busybox wget --help >/dev/null 2>&1 && flavours+=(busybox)
for flavour in "${flavours[@]}"; do
	bin="${work}/real-${flavour}"
	mkdir -p "${bin}"
	if [[ "${flavour}" == busybox ]]; then
		printf '#!/bin/sh\nexec busybox wget "$@"\n' >"${bin}/wget"
	else
		ln -s "$(command -v wget)" "${bin}/wget"
	fi
	chmod +x "${bin}/wget" 2>/dev/null || true
	for c in ok:0 denied:2 unset:3; do
		rc=0
		PATH="${bin}:${PATH}" JACKUI_CONTROL_TOKEN=secret JACKUI_REFRESH_RETRIES=3 JACKUI_REFRESH_DELAY=0 \
			JACKUI_REFRESH_URL="http://127.0.0.1:${port}/${c%%:*}" \
			sh "${REFRESH}" >"${work}/out" 2>&1 || rc=$?
		[[ "${rc}" == "${c##*:}" ]] || fail "${flavour} wget /${c%%:*}: exit ${rc}, want ${c##*:}; output: $(cat "${work}/out")"
	done
done
echo "gluetun-port-refresh tests: PASS (real wget legs: ${flavours[*]:-none})"
