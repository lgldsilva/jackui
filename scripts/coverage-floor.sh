coverage_total() {
	local out rc=0
	out="$(go tool cover -func="$1")" || rc=$?
	if ((rc != 0)); then
		printf 'go tool cover failed for %s\n' "$1" >&2
		return "${rc}"
	fi
	printf '%s\n' "$out" | LC_ALL=C awk '/^total:/ { gsub(/[%()]/, "", $3); print $3 }'
}

coverage_floor_check() {
	local total=$1 baseline_file=$2 update=${3:-0}
	[[ "$total" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { printf "coverage total is not a number: '%s'\n" "$total" >&2; return 2; }
	case "$update" in
		0|1) ;;
		*) printf 'UPDATE_COVERAGE_BASELINE must be 0 or 1\n' >&2; return 64 ;;
	esac
	return 0
}
