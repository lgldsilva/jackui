#!/usr/bin/env bash
set -u

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
HELPER="${ROOT}/scripts/coverage-floor.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
failed=0
passed=0

run_case() {
	local name=$1; shift
	if "$@"; then
		passed=$((passed + 1))
	else
		printf 'FAIL: %s\n' "$name" >&2
		failed=$((failed + 1))
	fi
}

case_check() {
	local expect=$1 total=$2 update=${3:-0} initial=${4:-78.5} rc=0 dir baseline out
	dir="$(mktemp -d "${TMP}/case.XXXXXX")"
	baseline="${dir}/baseline.txt"
	[[ "$initial" == missing ]] || printf '%s\n' "$initial" >"$baseline"
	out="$(ARTIFACT_DIR="$dir/artifacts" bash -c 'source "$1"; coverage_floor_check "$2" "$3" "${4:-0}"' _ "$HELPER" "$total" "$baseline" "$update" 2>&1)" || rc=$?
	[[ $rc -eq $expect ]] || { printf 'expected rc %s got %s (%s)\n' "$expect" "$rc" "$out" >&2; return 1; }
	printf '%s\n' "$out" >"${dir}/output"
	case "$total:$update:$initial" in
		78.37:1:78.5|78.3:1:77.0) [[ "$(cat "$baseline")" == 78.3 ]] || return 1 ;;
		78.0:1:78.5) [[ "$out" == *refusing* ]] || return 1 ;;
		78.5:0:missing) [[ "$out" == *'measured total'* ]] || return 1 ;;
		78.6:1:77.0) [[ "$(cat "$baseline")" == 78.6 && ! -e "${dir}/artifacts/go-coverage-baseline.txt" ]] || return 1 ;;
	esac
}

run_case 'below floor fails' case_check 1 78.0 0 78.5
run_case 'drop equal to tolerance passes' case_check 0 78.3 0 78.5
run_case 'equal passes' case_check 0 78.5 0 78.5
run_case 'within tolerance passes' case_check 0 78.4 0 78.5
run_case 'update writes the total rounded down' case_check 0 78.37 1 78.0
run_case 'update keeps a one-decimal total' case_check 0 78.3 1 77.0
run_case 'update refuses to lower the floor' case_check 1 78.0 1 78.5
run_case 'missing baseline fails clearly' case_check 2 78.5 0 missing
run_case 'garbage total fails clearly' case_check 2 abc 0 78.5
run_case 'invalid update token fails clearly' case_check 64 78.5 true 78.5
run_case 'update without ARTIFACT_DIR writes only the baseline' case_check 0 78.6 1 77.0

missing_profile() {
	local out rc=0
	out="$(bash -c 'source "$1"; coverage_total "$2"' _ "$HELPER" "$TMP/no-profile" 2>&1)" || rc=$?
	[[ $rc -ne 0 && "$out" == *'go tool cover failed'* ]]
}
run_case 'coverage_total fails on a missing profile' missing_profile

strict_below() { local dir rc=0; dir="$(mktemp -d "${TMP}/strict.XXXXXX")"; printf '78.5\n' >"$dir/base"; bash -c 'set -euo pipefail; source "$1"; coverage_floor_check 78.0 "$2"' _ "$HELPER" "$dir/base" >/dev/null 2>&1 || rc=$?; [[ $rc -eq 1 ]]; }
run_case 'below floor fails under set -euo pipefail' strict_below
strict_equal() { local dir; dir="$(mktemp -d "${TMP}/strict.XXXXXX")"; printf '78.5\n' >"$dir/base"; bash -c 'set -euo pipefail; source "$1"; coverage_floor_check 78.5 "$2"' _ "$HELPER" "$dir/base" >/dev/null 2>&1; }
run_case 'equal passes under set -euo pipefail' strict_equal

real_profile() {
	if ! command -v go >/dev/null 2>&1; then printf 'SKIP: go not installed\n'; return 0; fi
	local dir total
	dir="$(mktemp -d "${TMP}/covprobe.XXXXXX")"
	(cd "$dir" && go mod init covprobe >/dev/null && printf 'package covprobe\nfunc Value() int { return 1 }\n' >probe.go && printf 'package covprobe\nimport "testing"\nfunc TestValue(t *testing.T) { if Value()!=1 { t.Fatal("bad") } }\n' >probe_test.go && GOPROXY=off GOFLAGS='' GOTOOLCHAIN=local go test -coverprofile=coverage.out . >/dev/null)
	total="$(cd "$dir" && bash -c 'source "$1"; coverage_total "$2"' _ "$HELPER" "$dir/coverage.out")"
	[[ "$total" =~ ^[0-9]+(\.[0-9]+)?$ ]]
}
run_case 'coverage_total reads a real profile' real_profile
printf '%s failed, %s passed\n' "$failed" "$passed"
((failed == 0))
