#!/usr/bin/env bash
# shellcheck disable=SC2016 # The single-quoted payload is evaluated by bash -c.
set -u

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
HELPER="${ROOT}/scripts/coverage-floor.sh"
HELPER_DIR="${ROOT}/scripts"
BASELINE_IN_TREE="${ROOT}/scripts/go-coverage-baseline.txt"
BASELINE_BEFORE="$(<"$BASELINE_IN_TREE")"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
failed=0
passed=0
skipped=0
readonly SKIP_RC=77 # any rc the helper never returns

run_case() {
	local name=$1 rc=0
	shift
	"$@" || rc=$?
	case "$rc" in
		0) passed=$((passed + 1)) ;;
		"$SKIP_RC") skipped=$((skipped + 1)); printf 'SKIP: %s\n' "$name" ;;
		*) printf 'FAIL: %s\n' "$name" >&2; failed=$((failed + 1)) ;;
	esac
}

case_check() {
	local spec=$1 expect total update initial expected_file expected_message artifact_mode spec_total
	local rc=0 dir baseline out artifact_dir
	IFS=: read -r expect total update initial expected_file expected_message artifact_mode <<<"$spec"
	spec_total=$total
	artifact_mode=${artifact_mode:-copy}
	dir="$(mktemp -d "${TMP}/case.XXXXXX")"
	baseline="${dir}/baseline.txt"
	artifact_dir="${dir}/artifacts"
	[[ "$initial" == missing ]] || printf '%s\n' "$initial" >"$baseline"
	if [[ "$update" == 1 && "$artifact_mode" == copy ]]; then mkdir -p "$artifact_dir"; fi
	if [[ "$artifact_mode" == unset ]]; then
		out="$(env -u ARTIFACT_DIR bash -c 'source "$1"; coverage_floor_check "$2" "$3" "$4"' _ "$HELPER" "$spec_total" "$baseline" "$update" 2>&1)" || rc=$?
	else
		out="$(ARTIFACT_DIR="$artifact_dir" bash -c 'source "$1"; coverage_floor_check "$2" "$3" "$4"' _ "$HELPER" "$spec_total" "$baseline" "$update" 2>&1)" || rc=$?
	fi
	[[ $rc -eq $expect ]] || { printf 'expected rc %s got %s (%s)\n' "$expect" "$rc" "$out" >&2; return 1; }
	if [[ -n "$expected_message" && "$out" != *"$expected_message"* ]]; then
		printf 'expected output to contain %q, got: %s\n' "$expected_message" "$out" >&2
		return 1
	fi
	if [[ -n "$expected_file" && ( ! -f "$baseline" || "$(<"$baseline")" != "$expected_file" ) ]]; then
		printf 'expected baseline content %q, got %q\n' "$expected_file" "$(cat "$baseline" 2>/dev/null || true)" >&2
		return 1
	fi
	if [[ "$update" == 1 && "$expect" == 0 && "$artifact_mode" == copy ]]; then
		if [[ ! -f "${artifact_dir}/go-coverage-baseline.txt" || "$(<"${artifact_dir}/go-coverage-baseline.txt")" != "$expected_file" ]]; then
			printf 'expected artifact baseline content %q\n' "$expected_file" >&2
			return 1
		fi
	elif [[ -e "${artifact_dir}/go-coverage-baseline.txt" ]]; then
		printf 'unexpected artifact baseline copy\n' >&2
		return 1
	fi
	[[ "$(<"$BASELINE_IN_TREE")" == "$BASELINE_BEFORE" ]] || { printf 'repository baseline was modified by test case\n' >&2; return 1; }
	[[ "$(<"$HELPER_DIR/go-coverage-baseline.txt")" == "$BASELINE_BEFORE" && ! -e "$ROOT/go-coverage-baseline.txt" ]] || { printf 'unexpected baseline file created outside the case directory\n' >&2; return 1; }
}

# Each spec is rc:total:update:initial:expected-file:output-substring:artifact-mode.
run_case 'below floor fails' case_check '1:78.0:0:78.5::below the floor'
run_case 'drop equal to tolerance passes' case_check '0:23.4:0:23.6::meets the floor'
run_case 'drop beyond tolerance fails' case_check '1:78.2:0:78.5::below the floor'
run_case 'boundary just inside tolerance passes' case_check '0:78.299999999:0:78.5::meets the floor'
run_case 'equal passes' case_check '0:78.5:0:78.5::meets the floor'
run_case 'within tolerance passes' case_check '0:78.4:0:78.5::meets the floor'
run_case 'update writes the total rounded down' case_check '0:78.37:1:78.0:78.3:updated to 78.3%'
run_case 'update keeps a one-decimal total' case_check '0:78.3:1:77.0:78.3:updated to 78.3%'
run_case 'update refuses to lower the floor' case_check '1:78.0:1:78.5:78.5:refusing'
run_case 'update refuses a drop within tolerance' case_check '1:78.4:1:78.5:78.5:refusing'
run_case 'update keeps the floor when equal' case_check '0:78.5:1:78.5:78.5:updated to 78.5%'
run_case 'missing baseline fails clearly' case_check '2:78.5:0:missing::measured total'
unreadable_baseline() {
	[[ $(id -u) -ne 0 ]] || return "$SKIP_RC"
	local dir baseline out rc=0
	dir="$(mktemp -d "${TMP}/unreadable.XXXXXX")"
	baseline="${dir}/baseline.txt"
	printf '78.5\n' >"$baseline"
	chmod 000 "$baseline"
	out="$(bash -c 'source "$1"; coverage_floor_check 78.5 "$2" 0' _ "$HELPER" "$baseline" 2>&1)" || rc=$?
	chmod 644 "$baseline"
	[[ $rc -eq 2 && "$out" == *'cannot read baseline'* && "$out" == *'measured total'* ]]
}
run_case 'unreadable baseline fails clearly' unreadable_baseline
run_case 'garbage total fails clearly' case_check '2:abc:0:78.5::not a number'
run_case 'invalid update token fails clearly' case_check '64:78.5:true:78.5::must be 0 or 1'
run_case 'update without ARTIFACT_DIR writes only the baseline' case_check '0:78.6:1:77.0:78.6:updated to 78.6%:unset'
run_case 'update skips the artifact copy when the dir is missing' case_check '0:78.6:1:78.5:78.6:artifact copy skipped:missing'

unwritable_artifact_dir() {
	[[ $(id -u) -ne 0 ]] || return "$SKIP_RC"
	local dir baseline out rc=0 artifact_dir
	dir="$(mktemp -d "${TMP}/artifact-unwritable.XXXXXX")"
	baseline="${dir}/baseline.txt"
	artifact_dir="${dir}/artifacts"
	printf '78.5\n' >"$baseline"
	mkdir "$artifact_dir"
	chmod 555 "$artifact_dir"
	out="$(ARTIFACT_DIR="$artifact_dir" bash -c 'source "$1"; coverage_floor_check 78.6 "$2" 1' _ "$HELPER" "$baseline" 2>&1)" || rc=$?
	chmod 755 "$artifact_dir"
	[[ $rc -eq 1 && "$out" == *'cannot write'* && "$out" == *'baseline '* && "$out" == *'was written'* && "$out" != *updated* ]]
}
run_case 'update fails clearly on an unwritable artifact dir' unwritable_artifact_dir

unwritable_baseline() {
	[[ $(id -u) -ne 0 ]] || return "$SKIP_RC"
	local dir baseline out rc=0
	dir="$(mktemp -d "${TMP}/unwritable.XXXXXX")"
	baseline="${dir}/baseline.txt"
	printf '78.5\n' >"$baseline"
	chmod 444 "$baseline"
	out="$(ARTIFACT_DIR="${dir}/artifacts" bash -c 'source "$1"; coverage_floor_check 78.6 "$2" 1' _ "$HELPER" "$baseline" 2>&1)" || rc=$?
	chmod 644 "$baseline"
	[[ $rc -ne 0 && "$out" == *'cannot write baseline'* && "$out" != *updated* ]]
}
run_case 'update fails clearly on an unwritable baseline' unwritable_baseline

missing_profile() {
	local out rc=0
	out="$(bash -c 'source "$1"; coverage_total "$2"' _ "$HELPER" "$TMP/no-profile" 2>&1)" || rc=$?
	[[ $rc -ne 0 && "$out" == *'go tool cover failed'* ]]
}
run_case 'coverage_total fails on a missing profile' missing_profile

strict_below() {
	local dir out rc=0
	dir="$(mktemp -d "${TMP}/strict.XXXXXX")"
	printf '78.5\n' >"$dir/base"
	out="$(bash -c 'set -euo pipefail; source "$1"; coverage_floor_check 78.0 "$2"' _ "$HELPER" "$dir/base" 2>&1)" || rc=$?
	[[ $rc -eq 1 ]] || { printf 'expected rc 1 got %s (%s)\n' "$rc" "$out" >&2; return 1; }
}
run_case 'below floor fails under set -euo pipefail' strict_below
strict_equal() {
	local dir out rc=0
	dir="$(mktemp -d "${TMP}/strict.XXXXXX")"
	printf '78.5\n' >"$dir/base"
	out="$(bash -c 'set -euo pipefail; source "$1"; coverage_floor_check 78.5 "$2"' _ "$HELPER" "$dir/base" 2>&1)" || rc=$?
	[[ $rc -eq 0 ]] || { printf 'expected rc 0 got %s (%s)\n' "$rc" "$out" >&2; return 1; }
}
run_case 'equal passes under set -euo pipefail' strict_equal

real_profile() {
	if ! command -v go >/dev/null 2>&1; then return "$SKIP_RC"; fi
	local dir total out
	dir="$(mktemp -d "${TMP}/covprobe.XXXXXX")"
	out="$(timeout 120 bash -c '
		cd "$1" || exit 1
		out="$(go mod init covprobe 2>&1)" || { printf "%s\\n" "$out" >&2; exit 1; }
		printf "package covprobe\\nfunc Value() int { return 1 }\\n" >probe.go
		printf "package covprobe\\nimport \\\"testing\\\"\\nfunc TestValue(t *testing.T) { if Value()!=1 { t.Fatal(\\\"bad\\\") } }\\n" >probe_test.go
		out="$(env GOPROXY=off GOFLAGS= GOWORK=off GOTOOLCHAIN=local go test -timeout 60s -coverprofile=coverage.out . 2>&1)" || { printf "%s\\n" "$out" >&2; exit 1; }
	' _ "$dir" 2>&1)" || { printf '%s\n' "$out" >&2; return 1; }
	total="$(cd "$dir" && bash -c 'source "$1"; coverage_total "$2"' _ "$HELPER" "$dir/coverage.out")"
	if [[ -z "$total" ]]; then printf 'real profile produced no total\n' >&2; return 1; fi
	[[ "$total" == 100.0 ]]
}
run_case 'coverage_total reads a real profile' real_profile
printf '%s failed, %s passed, %s skipped\n' "$failed" "$passed" "$skipped"
((failed == 0))
