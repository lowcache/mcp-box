# Security Hardening Controls

These are the controls applied by `mcp-box` to every run (container backend), in addition to the
policy, tool guard, secret, and audit layers documented in
[CLI Reference](cli-reference.md).

## Strict sandboxing

- **Immutable root (`--read-only`)**: the entire root filesystem is mounted read-only.
- **Transient state (`--tmpfs`)**: writable `/tmp` and `/run` exist solely in RAM and disappear
  when the sandbox stops; both are mounted `noexec,nosuid,nodev` (64 MiB and 16 MiB).
- **Zero capabilities (`--cap-drop=ALL`)**: running processes have no Linux kernel capabilities.
- **No privilege escalation (`no-new-privileges:true`)**: prevents elevation to root inside the
  sandbox.
- **Resource bounds**: every run defaults to 256 pids, 1 GiB memory, and 2 CPUs, overridable with
  `--pids-limit`, `--memory`, and `--cpus`.
- **Per-profile network policy**:
  - Most sandboxes default to `--network none`.
  - Network modes are explicit and opt-in; only `none` and `bridge` are accepted.
  - The `fetch` profile uses `bridge`, but launches the fetch server through an in-container
    SSRF guard that rejects private, loopback, link-local, reserved, and cloud-metadata
    destinations and allows only TCP 80/443.
- **Scoped workspaces**: only directories mounted with `--workspace` are visible at
  `/workspace`; `--workspace-readonly` or `--profile readonly` makes them read-only.

## Correct file ownership

Containers run mapped to the host UID/GID (`--user $(id -u):$(id -g)` on Unix), so files written
to mounted workspaces are owned by you, not root.

## Tool and secret handling

- **Tool policy proxy**: `tools/list` filtering, `tools/call` blocking, and external approval
  hooks.
- **File-based secrets**: `--secret KEY=HOSTPATH` mounts a host file read-only at
  `/run/secrets/KEY` and sets `KEY_FILE`, keeping secret values out of container environment
  metadata.
- **Environment caveat**: `-e` and `--env-file` values are visible to the local engine daemon via
  inspect; file-based secrets are preferred for sensitive values.

## Image and supply-chain controls

- **Version-matched images**: released binaries use
  `ghcr.io/lowcache/mcp-box-<server>:<cli-version>`; dev builds use `latest`.
- **Nix reproducibility**: local image builds use the repository's pinned flake lock; if Nix is
  absent or the build fails, `mcp-box` falls back to GHCR.
- **Digest pinning**: `--image-digest sha256:...` (or `image_digest` in policy/spec files) fails
  closed if the local image does not match.
- **Signatures and provenance**: published images are cosign-signed; releases include signed
  checksums, SBOMs, build-provenance attestations, and signed per-version image digest manifests.

See [Threat Model](threat-model.md) for the boundary scope and caveats, and
[SECURITY.md](../SECURITY.md) for verification commands.
