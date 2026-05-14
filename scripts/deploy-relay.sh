#!/usr/bin/env bash

set -euo pipefail

usage() {
  cat <<'EOF'
Usage:
  ./scripts/deploy-relay.sh \
    --agent-secret <secret> \
    --token-secret <secret> \
    [--tag v0.1.0] \
    [--install-dir /opt/4port] \
    [--listen :9000] \
    [--http-listen :8080] \
    [--relay-public-addr relay.example.com:9000] \
    [--repo qiufeihai/4Port] \
    [--download-targets darwin/amd64,darwin/arm64,windows/amd64]

This script:
  1. Downloads release archives from GitHub Releases
  2. Extracts them into <install-dir>/release/
  3. Starts relay with systemd when available, otherwise falls back to nohup

Default repo:
  qiufeihai/4Port

Default release:
  latest GitHub Release
EOF
}

detect_linux_target() {
  local arch
  case "$(uname -s)" in
    Linux) ;;
    *)
      echo "only Linux hosts are supported by deploy-relay.sh" >&2
      exit 1
      ;;
  esac

  case "$(uname -m)" in
    x86_64|amd64)
      arch="amd64"
      ;;
    aarch64|arm64)
      arch="arm64"
      ;;
    *)
      echo "unsupported architecture: $(uname -m)" >&2
      exit 1
      ;;
  esac

  printf 'linux/%s\n' "${arch}"
}

contains_target() {
  local needle="$1"
  shift
  local item
  for item in "$@"; do
    if [[ "${item}" == "${needle}" ]]; then
      return 0
    fi
  done
  return 1
}

require_cmd() {
  local cmd="$1"
  if ! command -v "${cmd}" >/dev/null 2>&1; then
    echo "missing required command: ${cmd}" >&2
    exit 1
  fi
}

download_and_extract() {
  local archive_url="$1"
  local strip_target_dir="${2:-false}"
  local target_dir="${3:-}"
  local required="${4:-true}"
  local tmp_archive
  tmp_archive="$(mktemp)"

  echo "==> downloading $(basename "${archive_url}")"
  if ! curl -fsSL "${archive_url}" -o "${tmp_archive}"; then
    rm -f "${tmp_archive}"
    if [[ "${required}" == "true" ]]; then
      return 1
    fi
    echo "warning: optional archive not found: ${archive_url}" >&2
    return 0
  fi
  if [[ "${strip_target_dir}" == "true" && -n "${target_dir}" ]]; then
    rm -rf "${INSTALL_DIR}/release/${target_dir}"
  fi
  tar -xzf "${tmp_archive}" -C "${INSTALL_DIR}"
  rm -f "${tmp_archive}"
}

REPO="qiufeihai/4Port"
TAG=""
RELEASE_PATH=""
INSTALL_DIR="/opt/4port"
LISTEN=":9000"
HTTP_LISTEN=":8080"
RELAY_PUBLIC_ADDR=""
AGENT_SECRET=""
TOKEN_SECRET=""
SERVICE_NAME="4port-relay"
SERVER_TARGET=""
DOWNLOAD_TARGETS=(
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
)

while [[ $# -gt 0 ]]; do
  case "$1" in
    --repo)
      REPO="$2"
      shift 2
      ;;
    --tag)
      TAG="$2"
      shift 2
      ;;
    --install-dir)
      INSTALL_DIR="$2"
      shift 2
      ;;
    --listen)
      LISTEN="$2"
      shift 2
      ;;
    --http-listen)
      HTTP_LISTEN="$2"
      shift 2
      ;;
    --relay-public-addr)
      RELAY_PUBLIC_ADDR="$2"
      shift 2
      ;;
    --agent-secret)
      AGENT_SECRET="$2"
      shift 2
      ;;
    --token-secret)
      TOKEN_SECRET="$2"
      shift 2
      ;;
    --service-name)
      SERVICE_NAME="$2"
      shift 2
      ;;
    --download-targets)
      IFS=',' read -r -a DOWNLOAD_TARGETS <<<"$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown flag: $1" >&2
      usage
      exit 1
      ;;
  esac
done

if [[ -z "${AGENT_SECRET}" || -z "${TOKEN_SECRET}" ]]; then
  echo "--agent-secret and --token-secret are required" >&2
  usage
  exit 1
fi

if [[ -n "${TAG}" ]]; then
  RELEASE_PATH="download/${TAG}"
else
  RELEASE_PATH="latest/download"
fi

require_cmd curl
require_cmd tar
SERVER_TARGET="$(detect_linux_target)"

if ! contains_target "${SERVER_TARGET}" "${DOWNLOAD_TARGETS[@]}"; then
  DOWNLOAD_TARGETS=("${SERVER_TARGET}" "${DOWNLOAD_TARGETS[@]}")
fi

mkdir -p "${INSTALL_DIR}/release"

for target in "${DOWNLOAD_TARGETS[@]}"; do
  goos="${target%%/*}"
  goarch="${target##*/}"
  if [[ -z "${goos}" || -z "${goarch}" || "${goos}" == "${goarch}" ]]; then
    echo "invalid target: ${target}" >&2
    exit 1
  fi

  target_dir="${goos}-${goarch}"
  archive_name="4port-release-${target_dir}.tar.gz"
  archive_url="https://github.com/${REPO}/releases/${RELEASE_PATH}/${archive_name}"
  download_and_extract "${archive_url}" true "${target_dir}"

  if [[ "${goos}" == "darwin" ]]; then
    desktop_archive_name="4port-desktop-${target_dir}.tar.gz"
    desktop_archive_url="https://github.com/${REPO}/releases/${RELEASE_PATH}/${desktop_archive_name}"
    download_and_extract "${desktop_archive_url}" false "" false
  fi
done

RELAY_BIN="${INSTALL_DIR}/release/${SERVER_TARGET/\//-}/4port-relay"
if [[ ! -x "${RELAY_BIN}" ]]; then
  echo "relay binary not found after extraction: ${RELAY_BIN}" >&2
  exit 1
fi

ENV_FILE="${INSTALL_DIR}/relay.env"
cat > "${ENV_FILE}" <<EOF
LISTEN=${LISTEN}
HTTP_LISTEN=${HTTP_LISTEN}
RELAY_PUBLIC_ADDR=${RELAY_PUBLIC_ADDR}
AGENT_SECRET=${AGENT_SECRET}
TOKEN_SECRET=${TOKEN_SECRET}
RELAY_BIN=${RELAY_BIN}
EOF

mkdir -p "${INSTALL_DIR}/logs"

start_command='exec "$RELAY_BIN" serve --listen "$LISTEN" --http-listen "$HTTP_LISTEN"'
if [[ -n "${RELAY_PUBLIC_ADDR}" ]]; then
  start_command+=' --relay-public-addr "$RELAY_PUBLIC_ADDR"'
fi
start_command+=' --agent-secret "$AGENT_SECRET" --token-secret "$TOKEN_SECRET"'

if command -v systemctl >/dev/null 2>&1 && [[ "$(id -u)" -eq 0 ]]; then
  unit_file="/etc/systemd/system/${SERVICE_NAME}.service"
  cat > "${unit_file}" <<EOF
[Unit]
Description=4Port Relay
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=${INSTALL_DIR}
EnvironmentFile=${ENV_FILE}
ExecStart=/bin/sh -lc '${start_command}'
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

  systemctl daemon-reload
  systemctl enable --now "${SERVICE_NAME}"
  echo
  echo "relay started with systemd service: ${SERVICE_NAME}"
else
  pid_file="${INSTALL_DIR}/relay.pid"
  if [[ -f "${pid_file}" ]] && kill -0 "$(cat "${pid_file}")" >/dev/null 2>&1; then
    kill "$(cat "${pid_file}")"
  fi

  (
    cd "${INSTALL_DIR}"
    set -a
    # shellcheck disable=SC1090
    source "${ENV_FILE}"
    set +a
    nohup /bin/sh -lc "${start_command}" > "${INSTALL_DIR}/logs/relay.log" 2>&1 &
    echo $! > "${pid_file}"
  )

  echo
  echo "relay started in background, pid=$(cat "${pid_file}")"
fi

echo "install dir: ${INSTALL_DIR}"
echo "relay binary: ${RELAY_BIN}"
echo "control plane: http://127.0.0.1${HTTP_LISTEN}"
if [[ -n "${TAG}" ]]; then
  echo "release: ${TAG}"
else
  echo "release: latest"
fi
echo "download targets: ${DOWNLOAD_TARGETS[*]}"
