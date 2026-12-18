#!/usr/bin/env bash
#
# install.sh — download a release binary, verify its checksum, and install it.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/lowcache/mcp-box/main/scripts/install.sh | bash
#   MCP_BOX_VERSION=1.1.0 MCP_BOX_INSTALL_DIR="$HOME/.local/bin" scripts/install.sh
#
# If cosign is installed and the release publishes signature/certificate assets,
# the checksum file signature is verified before installing.

set -euo pipefail

REPO="lowcache/mcp-box"
VERSION="${MCP_BOX_VERSION:-latest}"
INSTALL_DIR="${MCP_BOX_INSTALL_DIR:-$HOME/.local/bin}"

case "$(uname -s)" in
  Linux) os="linux" ;;
  Darwin) os="darwin" ;;
  *) echo "Unsupported OS: $(uname -s). Use a release binary or WSL for Linux containers." >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [ "$VERSION" = "latest" ]; then
  tag=$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" \
    | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"v\([^"]*\)".*/\1/p' \
    | head -n 1)
  if [ -z "$tag" ]; then
    echo "Could not resolve the latest release tag." >&2
    exit 1
  fi
else
  tag="${VERSION#v}"
fi

base="https://github.com/${REPO}/releases/download/v${tag}"
binary="mcp-box-${os}-${arch}"
checksum_file="mcp-box_${tag}_checksums.txt"
tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

echo "Downloading mcp-box v${tag} (${os}/${arch})..."
curl -fsSL "${base}/${binary}" -o "${tmpdir}/${binary}"
curl -fsSL "${base}/${checksum_file}" -o "${tmpdir}/${checksum_file}"
curl -fsSL "${base}/${checksum_file}.sig" -o "${tmpdir}/${checksum_file}.sig" 2>/dev/null || true
curl -fsSL "${base}/${checksum_file}.pem" -o "${tmpdir}/${checksum_file}.pem" 2>/dev/null || true

if command -v cosign >/dev/null 2>&1 && [ -s "${tmpdir}/${checksum_file}.sig" ] && [ -s "${tmpdir}/${checksum_file}.pem" ]; then
  echo "Verifying checksum signature with cosign..."
  cosign verify-blob \
    --certificate "${tmpdir}/${checksum_file}.pem" \
    --signature "${tmpdir}/${checksum_file}.sig" \
    --certificate-identity-regexp '^https://github\.com/lowcache/mcp-box/\.github/workflows/release\.yml@refs/tags/v.*$' \
    --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
    "${tmpdir}/${checksum_file}"
else
  echo "Skipping cosign signature verification (cosign or signed assets unavailable)." >&2
fi

expected=$(awk -v b="$binary" '$2 == b || $2 == "*"b {print $1}' "${tmpdir}/${checksum_file}")
if [ -z "$expected" ]; then
  echo "Could not find ${binary} in ${checksum_file}." >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "${tmpdir}/${binary}" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "${tmpdir}/${binary}" | awk '{print $1}')
else
  echo "No sha256sum or shasum found; cannot verify checksum." >&2
  exit 1
fi
if [ "$actual" != "$expected" ]; then
  echo "Checksum mismatch for ${binary}: expected ${expected}, got ${actual}" >&2
  exit 1
fi

mkdir -p "$INSTALL_DIR"
install -m 0755 "${tmpdir}/${binary}" "${INSTALL_DIR}/mcp-box"
echo "Installed ${INSTALL_DIR}/mcp-box (v${tag})."
case ":$PATH:" in
  *":${INSTALL_DIR}:"*) ;;
  *) echo "Note: ${INSTALL_DIR} is not in PATH." >&2 ;;
esac
