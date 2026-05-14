#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RELEASE_DIR="${ROOT_DIR}/release"

DEFAULT_TARGETS=(
  "linux/amd64"
  "linux/arm64"
)

usage() {
  cat <<'EOF'
Usage:
  ./scripts/build-release.sh
  ./scripts/build-release.sh linux/amd64 darwin/arm64 windows/amd64

Output:
  release/<goos>-<goarch>/
    4port-agent[.exe]
    4port-access[.exe]
    4port-relay[.exe]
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

mkdir -p "${RELEASE_DIR}"

build_one() {
  local target="$1"
  local goos="${target%%/*}"
  local goarch="${target##*/}"
  local suffix=""

  if [[ -z "${goos}" || -z "${goarch}" || "${goos}" == "${goarch}" ]]; then
    echo "invalid target: ${target}" >&2
    exit 1
  fi

  if [[ "${goos}" == "windows" ]]; then
    suffix=".exe"
  fi

  local out_dir="${RELEASE_DIR}/${goos}-${goarch}"
  mkdir -p "${out_dir}"

  echo "==> building ${goos}/${goarch}"
  GOOS="${goos}" GOARCH="${goarch}" CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" -o "${out_dir}/4port-agent${suffix}" ./cmd/agentd

  GOOS="${goos}" GOARCH="${goarch}" CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" -o "${out_dir}/4port-access${suffix}" ./cmd/fourportcli

  GOOS="${goos}" GOARCH="${goarch}" CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" -o "${out_dir}/4port-relay${suffix}" ./cmd/relayd

  cat > "${out_dir}/README.txt" <<EOF
4Port release target: ${goos}/${goarch}

Files:
- 4port-agent${suffix}: default starts local Agent GUI
- 4port-access${suffix}: default starts local Access GUI
- 4port-relay${suffix}: relay + web control plane

Examples:
- ./4port-agent${suffix}
- ./4port-access${suffix}
- ./4port-relay${suffix} serve --listen :9000 --http-listen :8080 --agent-secret <secret> --token-secret <secret>

Notes:
- Default targets are Linux-first for relay deployment on Ubuntu, CentOS 7, and Rocky VPS hosts.
- macOS targets are mainly for local development and testing.
EOF
}

cd "${ROOT_DIR}"
for target in "${targets[@]}"; do
  build_one "${target}"
done

echo
echo "release artifacts written to ${RELEASE_DIR}"
