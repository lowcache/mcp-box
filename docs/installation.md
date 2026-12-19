# Installation

Dependencies depend on the installation path:

- **Runtime boundary (all users):** Docker Engine (or a compatible engine such as rootless Podman
  via `MCP_BOX_ENGINE`) active locally.
- **Local image building (source flow with Nix):** Nix with experimental `flakes` and
  `nix-command` enabled.
- **CLI compilation (source flow with Go):** Go 1.22 or newer.
- **Zero-dependency fallback flow:** none beyond Docker. The precompiled CLI binary pulls the
  prebuilt multi-arch OCI images from GHCR into the local engine.

## Option A: Pre-built Go binary (no Nix, Docker-only)

For systems that only have Docker installed:

1. Install with the checksum-verifying script (Linux/macOS, amd64/arm64):
   ```bash
   curl -fsSL https://raw.githubusercontent.com/lowcache/mcp-box/main/scripts/install.sh | bash
   ```
   Or download the binary manually:
   ```bash
   curl -sSL https://github.com/lowcache/mcp-box/releases/latest/download/mcp-box-linux-amd64 -o mcp-box
   chmod +x mcp-box && mv mcp-box ~/.local/bin/
   ```
2. Verify the release (recommended): release checksums are signed keylessly with cosign; see
   [SECURITY.md](../SECURITY.md) for verification commands and SBOM/provenance assets.

On first execution, `mcp-box` detects the absence of Nix and pulls the prebuilt OCI image
matching its CLI version from `ghcr.io/lowcache` into the local engine.

Windows binaries are cross-compiled for amd64/arm64 (`mcp-box-windows-<arch>.exe`); run them
with Docker Desktop or use the Linux binary under WSL for Linux containers. The CLI has
platform-specific UID mapping support.

## Option B: From source via Nix flake (Nix/NixOS)

For systems running Nix/NixOS:

- Run directly without installing:
  ```bash
  nix run github:lowcache/mcp-box -- list
  ```
- Install to your user profile:
  ```bash
  nix profile install github:lowcache/mcp-box
  ```
- Declarative installation (NixOS / Home Manager):
  ```nix
  # flake.nix inputs:
  inputs.mcp-box.url = "github:lowcache/mcp-box";

  # In systemPackages or home.packages:
  inputs.mcp-box.packages.${pkgs.system}.default
  ```

On first execution, `mcp-box` builds the Go binary and OCI images from source and loads them
into the local engine.

## Option C: Compile from source (Go compiler)

If you want to compile the CLI binary manually without Nix:

1. Clone the repository:
   ```bash
   git clone https://github.com/lowcache/mcp-box.git
   cd mcp-box
   ```
2. Compile the binary (the Go module lives in `src/go`):
   ```bash
   cd src/go
   go build -o ../../mcp-box .
   ```

You can then run `./mcp-box` directly; it pulls OCI layers from the registry or builds locally
using Nix depending on the host environment.
