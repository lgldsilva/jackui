coverage_total() {
	local out rc=0
	out="$(go tool cover -func="$1")" || rc=$?
	if ((rc != 0)); then
		printf 'go tool cover failed for %s\n' "$1" >&2
		return "${rc}"
	fi
	printf '%s\n' "$out" | LC_ALL=C awk '/^total:/ { gsub(/[%()]/, "", $3); print $3 }'
}

coverage_floor_update() {
	local total=$1 baseline_file=$2 baseline=$3 rounded
	if printf '%s %s\n' "$total" "$baseline" | LC_ALL=C awk '{ exit !($1 < $2 - 1e-9) }'; then
		printf 'refusing to lower the floor: %s%% < %s%% (force it by editing the file)\n' "$total" "$baseline" >&2
		return 1
	fi
	rounded="$(printf '%s\n' "$total" | LC_ALL=C awk '{ v = $1 * 10; printf "%.1f", int(v) / 10 }')"
	printf '%s\n' "$rounded" >"$baseline_file" || { printf 'cannot write baseline %s\n' "$baseline_file" >&2; return 1; }
	if [[ -n "${ARTIFACT_DIR:-}" ]]; then
		if [[ -d "$ARTIFACT_DIR" ]]; then
			printf '%s\n' "$rounded" >"${ARTIFACT_DIR}/go-coverage-baseline.txt" || { printf 'cannot write %s\n' "${ARTIFACT_DIR}/go-coverage-baseline.txt" >&2; return 1; }
		else
			printf 'ARTIFACT_DIR %s is not a writable directory — copy skipped\n' "$ARTIFACT_DIR" >&2
		fi
	fi
	printf 'go coverage baseline updated to %s%%\n' "$rounded"
}

coverage_floor_check() {
	local total=$1 baseline_file=$2 update=${3:-0} baseline
	[[ "$total" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { printf "coverage total is not a number: '%s'\n" "$total" >&2; return 2; }
	case "$update" in
		0|1) ;;
		*) printf 'UPDATE_COVERAGE_BASELINE must be 0 or 1\n' >&2; return 64 ;;
	esac
	if [[ ! -f "$baseline_file" ]]; then
		printf 'baseline file missing: %s — measured total %s%%\n' "$baseline_file" "$total" >&2
		return 2
	fi
	[[ -r "$baseline_file" ]] || { printf 'cannot read baseline %s — measured total %s%%\n' "$baseline_file" "$total" >&2; return 2; }
	baseline="$(<"$baseline_file")"
	[[ "$baseline" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { printf "baseline is not a number: '%s'\n" "$baseline" >&2; return 2; }
	if [[ "$update" == 1 ]]; then
		coverage_floor_update "$total" "$baseline_file" "$baseline"
		return
	fi
	if printf '%s %s\n' "$total" "$baseline" | LC_ALL=C awk '{ exit !($1 < $2 - 0.2 - 1e-9) }'; then
		printf 'go coverage %s%% is below the floor %s%% (tolerance 0.2)\n' "$total" "$baseline" >&2
		return 1
	fi
	printf 'go coverage %s%% meets the floor %s%%\n' "$total" "$baseline"
}
