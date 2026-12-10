#!/usr/bin/env bash
# Commands run inside Dockerfile.ci.  Keep artifacts in the stopped ci container
# so the host orchestrator can retrieve them with `docker compose cp` on failure.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly SCRIPT_DIR
source "${SCRIPT_DIR}/coverage-floor.sh"

readonly ARTIFACT_DIR="${CI_ARTIFACT_DIR:-/artifacts}"
readonly SERVER_BIN=/tmp/jackui-ci-server
# The race detector multiplies runtime, so it is scoped to the packages that
# own goroutines and shared state instead of the whole module. Keep in sync
# with GO_RACE_PKGS in the Makefile (scripts/ci-container_test.sh checks both).
readonly RACE_PKGS=(
	./internal/streamer/...
	./internal/downloads/...
	./internal/transcode/...
	./internal/transfer/...
	./internal/localcache/...
	./internal/watchlist/...
	./internal/config/...
	./internal/ai/...
	./internal/localstream/...
	./internal/metrics/...
	./internal/tmdb/...
	./internal/transmissionrpc/...
)
# internal/handlers under the race detector does not fit the gate's budget, so
# only the tests that exist to catch a race run there. Names are checked by
# scripts/ci-container_test.sh: a -run filter matching nothing would pass.
readonly HANDLERS_RACE_RUN='^(TestConfigHandlers_ConcurrentWritesAndReadsAreRaceFree)$'
server_pid=""

stop_server() {
	local rc=$?
	if [[ -n "${server_pid}" ]] && kill -0 "${server_pid}" 2>/dev/null; then
		kill "${server_pid}" 2>/dev/null || true
		wait "${server_pid}" 2>/dev/null || true
	fi
	exit "${rc}"
}

wait_for_healthz() {
	for _ in {1..30}; do
		if curl --fail --silent --show-error http://127.0.0.1:8989/healthz >"${ARTIFACT_DIR}/healthz.json"; then
			return 0
		fi
		sleep 1
	done
	return 1
}

# Module fetches hit proxy.golang.org, whose transient errors have failed
# whole CI runs mid-`go test`. Download explicitly, with retries, up front.
download_modules_with_retry() {
	local attempt=1
	until go mod download; do
		attempt=$((attempt + 1))
		if ((attempt > 4)); then
			printf 'go mod download failed after 4 attempts\n' >&2
			return 1
		fi
		printf 'go mod download failed; retrying in %ds\n' "$((attempt * 10))" >&2
		sleep "$((attempt * 10))"
	done
}

# cmd/server embeds ui/dist, which only exists after the web build further
# down, so ./cmd/... would not even compile here. Seed a placeholder; vite's
# emptyOutDir replaces it before the smoke binary is built.
seed_ui_dist() {
	mkdir -p ui/dist
	[[ -n "$(ls -A ui/dist)" ]] || : >ui/dist/.placeholder
}

run_go_gates() {
	[[ -z "$(gofmt -l .)" ]]
	go vet ./cmd/... ./internal/...
	# The e2e specs carry the e2e build tag, so the line above never sees them;
	# vet them on their own so a broken suite fails here, not in the smoke job.
	go vet -tags e2e ./e2e/
	go test -p 4 -timeout 20m -coverprofile="${ARTIFACT_DIR}/coverage.out" ./cmd/... ./internal/...
	total="$(coverage_total "${ARTIFACT_DIR}/coverage.out")"
	coverage_floor_check "${total}" "${SCRIPT_DIR}/go-coverage-baseline.txt" "${UPDATE_COVERAGE_BASELINE:-0}"
	go test -race -timeout 20m "${RACE_PKGS[@]}"
	go test -race -timeout 5m -run "${HANDLERS_RACE_RUN}" ./internal/handlers/
	run_sc004
}

# SC-004 (encrypted mounts): on the ARM CI node, encrypted sequential reads
# keep >= 70% of plaintext throughput on the homelab media source and start
# <= 1 s slower. Runs alone, after the parallel suites, so the numbers are not
# skewed by them; the table is kept as an artifact and recorded in
# specs/001-encrypted-mounts/research.md (R2).
run_sc004() {
	JACKUI_SC004=1 go test -run '^TestSC004$' -count=1 -v ./internal/atrest/ | tee "${ARTIFACT_DIR}/sc004.txt"
}

main() {
	mkdir -p "${ARTIFACT_DIR}" /tmp/jackui-ci-stream /tmp/jackui-ci-downloads /tmp/jackui-ci-library
	trap stop_server EXIT INT TERM

	download_modules_with_retry
	seed_ui_dist
	run_go_gates

	pushd web >/dev/null
	npm ci --ignore-scripts
	./node_modules/.bin/tsc --noEmit
	npm run lint
	npm run check:i18n
	npm test -- --coverage
	# lcov.info records paths relative to web/ (SF:src/...), but SonarCloud
	# analyses the repository root, where those files live under web/. Without
	# the prefix the scanner matches nothing and frontend coverage is silently
	# dropped, which is exactly what the gate exists to prevent.
	sed 's|^SF:|SF:web/|' coverage/lcov.info >"${ARTIFACT_DIR}/lcov.info"
	npm run build
	popd >/dev/null

	# Electron TypeScript gate. The root package carries electron,
	# electron-builder and typescript; --ignore-scripts skips the postinstall
	# (version.json generation + JS emit), which the --noEmit typecheck does
	# not need.
	npm ci --ignore-scripts
	./node_modules/.bin/tsc -p electron/tsconfig.json --noEmit

	# The patch is generated on the runner before the Docker build because .git
	# is intentionally excluded from this image and remote contexts.
	golangci-lint run --new-from-patch=.ci-golangci.patch ./...

	go build -o "${SERVER_BIN}" ./cmd/server
	# Keep the unavailable Jackett endpoint scoped to the smoke process. Config
	# tests must observe the normal default/fixture environment instead.
	JACKETT_URL=http://127.0.0.1:9 "${SERVER_BIN}" >"${ARTIFACT_DIR}/server.log" 2>&1 &
	server_pid=$!
	wait_for_healthz
	kill "${server_pid}"
	wait "${server_pid}"
	server_pid=""
}

main "$@"
