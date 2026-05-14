#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST_DIR="${ROOT_DIR}/dist"

DEFAULT_TARGETS=(
  "linux/amd64"
  "linux/arm64"
)

usage() {
  cat <<'EOF'
Usage:
  ./scripts/package-release.sh
  ./scripts/package-release.sh linux/amd64 linux/arm64 darwin/arm64 windows/amd64

Output:
  dist/4port-release-<goos>-<goarch>.tar.gz
  dist/SHA256SUMS.txt
EOF
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
  exit 0
fi

targets=("$@")
if [[ ${#targets[@]} -eq 0 ]]; then
  targets=("${DEFAULT_TARGETS[@]}")
fi

cd "${ROOT_DIR}"
"${ROOT_DIR}/scripts/build-release.sh" "${targets[@]}"

rm -rf "${DIST_DIR}"
mkdir -p "${DIST_DIR}"

for target in "${targets[@]}"; do
  goos="${target%%/*}"
  goarch="${target##*/}"
  if [[ -z "${goos}" || -z "${goarch}" || "${goos}" == "${goarch}" ]]; then
    echo "invalid target: ${target}" >&2
    exit 1
  fi

  target_dir="${goos}-${goarch}"
  archive="4port-release-${target_dir}.tar.gz"

  if [[ ! -d "${ROOT_DIR}/release/${target_dir}" ]]; then
    echo "missing release directory: release/${target_dir}" >&2
    exit 1
  fi

  tar -czf "${DIST_DIR}/${archive}" -C "${ROOT_DIR}" "release/${target_dir}"
done

(
  cd "${DIST_DIR}"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum ./*.tar.gz > SHA256SUMS.txt
  else
    shasum -a 256 ./*.tar.gz > SHA256SUMS.txt
  fi
)

echo
echo "packaged archives written to ${DIST_DIR}"
