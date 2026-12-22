#!/usr/bin/env bash
# Tests for scripts/promote-nvidia.sh and the wiring of promote.yml. `docker` is
# a stub registry on PATH, so nothing here touches the network.
# shellcheck disable=SC2016 # The workflow patterns are literal text.
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly SCRIPT_DIR
readonly WORKFLOW="${SCRIPT_DIR}/../.github/workflows/promote.yml"
readonly REPO=registry.test/owner/app
NVIDIA="sha256:$(printf 'a%.0s' {1..64})"
DEFAULT="sha256:$(printf 'b%.0s' {1..64})"
readonly NVIDIA DEFAULT
export NVIDIA DEFAULT

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/bin"
export CALLS="${work}/calls"
# Never the real job summary: fake digests there would mislead a rollback.
export GITHUB_STEP_SUMMARY="${work}/summary"

# Stub registry: v1.2.3 is the default image, v1.2.3-nvidia the NVIDIA one.
cat >"${work}/bin/docker" <<'STUB'
#!/usr/bin/env bash
echo "docker $*" >>"${CALLS:?}"
[[ "$3" == create ]] && exit "${STUB_CREATE:-0}"
ref="${*: -1}"
case "${ref}" in
*:v1.2.3-nvidia | *:nvidia | *@"${NVIDIA}") digest="${NVIDIA}" env='NVIDIA_VISIBLE_DEVICES=all' ;;
*:v1.2.3 | *@"${DEFAULT}") digest="${DEFAULT}" env='PATH=/bin' ;;
*) echo "${ref}: not found" >&2; exit 1 ;;
esac
case "$*" in
*'{{json .Image}}'*) printf '{"config":{"Env":["%s"]}}\n' "${env}" ;;
*) printf '{"digest":"%s"}\n' "${digest}" ;;
esac
STUB
chmod +x "${work}/bin/docker"

run() {
	: >"${CALLS}"
	PATH="${work}/bin:${PATH}" bash "${SCRIPT_DIR}/promote-nvidia.sh" "$@" >"${work}/out" 2>&1
}
expect_moved() {
	run "${REPO}" "$2" || fail "$1: expected success, got: $(cat "${work}/out")"
	grep -Fq "imagetools create --tag ${REPO}:nvidia ${REPO}@${NVIDIA}" "${CALLS}" ||
		fail "$1: :nvidia must point at the NVIDIA digest: $(cat "${CALLS}")"
}
expect_refused() {
	if run "${REPO}" "$2"; then fail "$1: expected failure"; fi
	if grep -Fq 'imagetools create' "${CALLS}"; then fail "$1: a tag was moved"; fi
}

expect_moved 'version resolves to its NVIDIA image' v1.2.3
expect_moved 'digest of an NVIDIA image' "${NVIDIA}"
if STUB_CREATE=1 run "${REPO}" v1.2.3; then fail 'a refused tag move must fail the job'; fi
expect_refused 'digest of the default image' "${DEFAULT}"
grep -Fq 'is not an NVIDIA image' "${work}/out" || fail 'the wrong image must be explained'
expect_refused 'release without a versioned NVIDIA tag' v0.1.0
grep -Fq 'promote their sha256 digest instead' "${work}/out" || fail 'the way out must be explained'
for bad in main nvidia v1.2 sha256:abc 'v1.2.3;id' ''; do
	expect_refused "invalid version '${bad}'" "${bad}"
	[[ ! -s "${CALLS}" ]] || fail "'${bad}' must be refused before docker runs"
done

grep -Fq 'run: bash scripts/promote-nvidia.sh "$IMAGE" "$VERSION"' "${WORKFLOW}" ||
	fail 'promote.yml must promote through scripts/promote-nvidia.sh'
if grep -Fq 'imagetools create' "${WORKFLOW}"; then
	fail 'promote.yml must not move the tag by itself'
fi

echo 'promote-nvidia tests passed'
