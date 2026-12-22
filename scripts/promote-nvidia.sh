#!/usr/bin/env bash
# Points :nvidia, the tag production follows, at an already published NVIDIA
# image: the deploy/rollback step of .github/workflows/promote.yml.
#
# Usage: scripts/promote-nvidia.sh <image-repository> <vX.Y.Z | sha256:digest>
#
# :vX.Y.Z is the default image, without CUDA/NVENC. A version therefore means
# :vX.Y.Z-nvidia, and whatever is asked for must be an NVIDIA image: promoting
# the default one would silently leave production on CPU transcoding.
#
# Needs docker buildx, jq and a logged-in registry.
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly SCRIPT_DIR

die() {
	printf '::error::%s\n' "$*" >&2
	exit 1
}

[[ $# -eq 2 ]] || die 'usage: promote-nvidia.sh <image-repository> <vX.Y.Z | sha256:digest>'
repo="$1"
version="$2"

if [[ "${version}" =~ ^sha256:[0-9a-f]{64}$ ]]; then
	digest="${version}"
elif [[ "${version}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	digest="$(docker buildx imagetools inspect --format '{{json .Manifest}}' "${repo}:${version}-nvidia" |
		jq -r '.digest // empty')" || digest=''
	[[ -n "${digest}" ]] ||
		die "${repo}:${version}-nvidia is missing or unreadable. Releases up to v0.128.1" \
			"have no such tag: promote their sha256 digest instead"
else
	die "version must be vMAJOR.MINOR.PATCH or sha256:<64 hex>, got '${version}'"
fi

ref="${repo}@${digest}"
config="$(docker buildx imagetools inspect --format '{{json .Image}}' "${ref}")" ||
	die "cannot read the image config of ${ref}"
[[ "${config}" == *'"NVIDIA_VISIBLE_DEVICES='* ]] ||
	die "${ref} is not an NVIDIA image; :nvidia was not moved"

exec bash "${SCRIPT_DIR}/release-images.sh" promote "${ref}" nvidia
