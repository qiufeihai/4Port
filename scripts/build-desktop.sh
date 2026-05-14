#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RELEASE_DIR="${ROOT_DIR}/release/$(go env GOOS)-$(go env GOARCH)"

mkdir -p "${RELEASE_DIR}"
cd "${ROOT_DIR}"

echo "==> building desktop agent"
go build -o "${RELEASE_DIR}/4port-agent-desktop" ./cmd/fourport-agent-desktop

echo "==> building desktop access"
go build -o "${RELEASE_DIR}/4port-access-desktop" ./cmd/fourport-access-desktop

echo
echo "desktop artifacts written to ${RELEASE_DIR}"
