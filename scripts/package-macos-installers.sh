#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST_DIR="${ROOT_DIR}/dist"

usage() {
  cat <<'EOF'
Usage:
  ./scripts/package-macos-installers.sh

Output:
  dist/4port-desktop-darwin-<goarch>.tar.gz
  dist/4port-agent-desktop-darwin-<goarch>.dmg
  dist/4port-access-desktop-darwin-<goarch>.dmg
EOF
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
  exit 0
fi

cd "${ROOT_DIR}"
"${ROOT_DIR}/scripts/build-macos-installers.sh"

target_dir="$(go env GOOS)-$(go env GOARCH)"
if [[ "${target_dir}" != darwin-* ]]; then
  echo "error: package-macos-installers.sh must run on macOS darwin target" >&2
  exit 1
fi

release_dir="${ROOT_DIR}/release/${target_dir}"
for path in \
  "${release_dir}/4port-agent-desktop" \
  "${release_dir}/4port-access-desktop" \
  "${release_dir}/4port-agent-desktop.app" \
  "${release_dir}/4port-access-desktop.app" \
  "${release_dir}/4port-agent-desktop.dmg" \
  "${release_dir}/4port-access-desktop.dmg"; do
  if [[ ! -e "${path}" ]]; then
    echo "error: missing expected output: ${path}" >&2
    exit 1
  fi
done

mkdir -p "${DIST_DIR}"
rm -f \
  "${DIST_DIR}/4port-desktop-${target_dir}.tar.gz" \
  "${DIST_DIR}/4port-agent-desktop-${target_dir}.dmg" \
  "${DIST_DIR}/4port-access-desktop-${target_dir}.dmg"

tar -czf "${DIST_DIR}/4port-desktop-${target_dir}.tar.gz" -C "${ROOT_DIR}" \
  "release/${target_dir}/4port-agent-desktop" \
  "release/${target_dir}/4port-access-desktop" \
  "release/${target_dir}/4port-agent-desktop.app" \
  "release/${target_dir}/4port-access-desktop.app" \
  "release/${target_dir}/4port-agent-desktop.dmg" \
  "release/${target_dir}/4port-access-desktop.dmg"

cp "${release_dir}/4port-agent-desktop.dmg" "${DIST_DIR}/4port-agent-desktop-${target_dir}.dmg"
cp "${release_dir}/4port-access-desktop.dmg" "${DIST_DIR}/4port-access-desktop-${target_dir}.dmg"

echo
echo "macOS desktop archives written to ${DIST_DIR}"
