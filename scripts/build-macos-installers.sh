#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RELEASE_DIR="${ROOT_DIR}/release/$(go env GOOS)-$(go env GOARCH)"
SIGN_IDENTITY="${APPLE_CODESIGN_IDENTITY:-}"
ICON_SCRIPT="${ROOT_DIR}/scripts/generate-macos-icon.swift"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "error: build-macos-installers.sh must run on macOS" >&2
  exit 1
fi

if [[ "$(go env GOOS)" != "darwin" ]]; then
  echo "error: current Go target is not darwin" >&2
  exit 1
fi

for tool in swift iconutil hdiutil codesign xattr plutil; do
  if ! command -v "${tool}" >/dev/null 2>&1; then
    echo "error: missing required tool: ${tool}" >&2
    exit 1
  fi
done

"${ROOT_DIR}/scripts/build-desktop.sh"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

generate_icns() {
  local kind="$1"
  local out_icns="$2"
  local iconset="${tmp_dir}/${kind}.iconset"

  rm -rf "${iconset}"
  mkdir -p "${iconset}"
  swift "${ICON_SCRIPT}" "${kind}" "${iconset}"
  iconutil -c icns "${iconset}" -o "${out_icns}"
}

sign_if_configured() {
  local target="$1"
  if [[ -z "${SIGN_IDENTITY}" ]]; then
    return
  fi
  codesign --force --deep --timestamp --options runtime --sign "${SIGN_IDENTITY}" "${target}"
}

build_app_bundle() {
  local bundle_name="$1"
  local bundle_id="$2"
  local source_binary="$3"
  local icon_name="$4"
  local app_dir="$5"

  local contents_dir="${app_dir}/Contents"
  local macos_dir="${contents_dir}/MacOS"
  local resources_dir="${contents_dir}/Resources"

  rm -rf "${app_dir}"
  mkdir -p "${macos_dir}" "${resources_dir}"

  cp "${source_binary}" "${macos_dir}/${bundle_name}"
  chmod +x "${macos_dir}/${bundle_name}"
  cp "${tmp_dir}/${icon_name}.icns" "${resources_dir}/${icon_name}.icns"

  cat > "${contents_dir}/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleDisplayName</key>
  <string>${bundle_name}</string>
  <key>CFBundleExecutable</key>
  <string>${bundle_name}</string>
  <key>CFBundleIconFile</key>
  <string>${icon_name}.icns</string>
  <key>CFBundleIdentifier</key>
  <string>${bundle_id}</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>${bundle_name}</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>0.1.0</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>LSMinimumSystemVersion</key>
  <string>12.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
EOF

  plutil -lint "${contents_dir}/Info.plist" >/dev/null
  xattr -cr "${app_dir}"
  sign_if_configured "${app_dir}"
}

build_dmg() {
  local app_dir="$1"
  local dmg_path="$2"
  local volume_name="$3"
  local stage_dir="${tmp_dir}/$(basename "${dmg_path}" .dmg)-stage"

  rm -rf "${stage_dir}" "${dmg_path}"
  mkdir -p "${stage_dir}"
  cp -R "${app_dir}" "${stage_dir}/"
  ln -s /Applications "${stage_dir}/Applications"

  hdiutil create -volname "${volume_name}" -srcfolder "${stage_dir}" -ov -format UDZO "${dmg_path}" >/dev/null
  sign_if_configured "${dmg_path}"
}

mkdir -p "${RELEASE_DIR}"

echo "==> generating app icons"
generate_icns "agent" "${tmp_dir}/agent.icns"
generate_icns "access" "${tmp_dir}/access.icns"

echo "==> building macOS app bundles"
build_app_bundle \
  "4Port Agent" \
  "ai.trae.fourport.agent.desktop" \
  "${RELEASE_DIR}/4port-agent-desktop" \
  "agent" \
  "${RELEASE_DIR}/4port-agent-desktop.app"

build_app_bundle \
  "4Port Access" \
  "ai.trae.fourport.access.desktop" \
  "${RELEASE_DIR}/4port-access-desktop" \
  "access" \
  "${RELEASE_DIR}/4port-access-desktop.app"

echo "==> building dmg installers"
build_dmg "${RELEASE_DIR}/4port-agent-desktop.app" "${RELEASE_DIR}/4port-agent-desktop.dmg" "4Port Agent"
build_dmg "${RELEASE_DIR}/4port-access-desktop.app" "${RELEASE_DIR}/4port-access-desktop.dmg" "4Port Access"

echo
echo "macOS installers written to ${RELEASE_DIR}"
if [[ -n "${SIGN_IDENTITY}" ]]; then
  echo "codesign applied with identity: ${SIGN_IDENTITY}"
else
  echo "codesign skipped (set APPLE_CODESIGN_IDENTITY to enable signing)"
fi
