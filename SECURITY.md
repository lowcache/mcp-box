# Security Policy

## Reporting a vulnerability

Please report security issues privately through GitHub's
[Security Advisories](https://github.com/lowcache/mcp-box/security/advisories/new)
for this repository. Do not open a public issue for an unpatched vulnerability.
Include the affected version, the server/flag involved, and a minimal reproduction
or proof of concept.

## Supported versions

| Version | Supported |
| :--- | :--- |
| 1.1.x | yes |
| < 1.1 | no |

## Threat model and scope

`mcp-box` reduces the blast radius of an MCP server running inside a Docker
sandbox. Docker (or a compatible runtime) is the enforcement boundary; this is
not a claim of kernel-escape-proof isolation. Runtime hardening includes a
read-only root, dropped capabilities, `no-new-privileges`, host UID/GID mapping,
pids/memory/CPU limits, `--tmpfs` with `noexec,nosuid,nodev`, and default
`--network none`. Only `none` and `bridge` are accepted network modes.

The `fetch` profile uses `bridge` networking, but its entrypoint launches the
official fetch server through an in-container egress guard. The guard resolves
each destination once, rejects private, loopback, link-local, reserved, and
cloud-metadata addresses, allows only TCP 80/443, and connects to the validated
address directly. This blocks common SSRF and metadata-theft paths; it is not a
general-purpose HTTP firewall.

Tool policy (`--allow-tools`, `--deny-tools`, `--approve-tools`,
`--approval-hook`, or the equivalent policy-file fields) is enforced by a stdio
JSON-RPC proxy in the CLI before requests reach the container. `tools/list`
results are filtered and blocked `tools/call` requests receive a JSON-RPC error.
Approval hooks run on the host, receive the call arguments on stdin, and must
exit 0 to allow the call. This is an application-layer guard for tool dispatch;
it does not replace the container isolation boundary.

`MCP_BOX_ENGINE` selects an alternate compatible container CLI (for example
`podman` for rootless setups). `--runtime` passes a container runtime name
through (for example `runsc` when gVisor is installed, or a Kata/Firecracker
runtime exposed by the engine); `mcp-box doctor` lists available runtimes.

Image digest pinning (`--image-digest sha256:...`, `image_digest` in policy and
spec files, or `mcp-box digest <server>` to inspect the local image id/repo
digests) makes `run` fail closed if the local image does not match the expected
digest. Release downloads can be verified via `scripts/install.sh`, which checks
the signed checksum file with cosign when available and always verifies SHA-256.

Documented caveats:

- Environment variables passed with `-e` or `--env-file` are visible to the
  local Docker daemon (`docker inspect`). `--env-file` avoids putting values in
  shell history and process arguments, but is not a secret store.
- `--secret KEY=HOSTPATH` (or `secrets` in policy/spec files) bind-mounts a host
  file read-only at `/run/secrets/KEY` and sets `KEY_FILE=/run/secrets/KEY`; the
  secret value is not placed in container environment metadata, but the host path
  is visible in Docker mount metadata and the file is readable by the sandboxed
  process that receives `KEY_FILE`.
- A compromised Docker daemon or host kernel is outside the model.
- The local audit log records launch metadata (server, profile, network, workspace,
  limits, runtime, exit code, duration); it does not record environment values.
- Image builds via Nix use the repository's flake lock; published GHCR images
  are version-tagged and signed, but signatures must be verified explicitly
  (`mcp-box verify <server>` or `cosign verify`).

## Verifying releases and images

Release checksums and container images are signed keylessly via Sigstore
cosign and GitHub OIDC. A release publishes `mcp-box_<version>_checksums.txt`
plus `.sig` and `.pem` assets, SBOMs for each binary, and GitHub build-provenance
attestations. Image publishing also attaches
`mcp-box_<version>_image_digests.json` (plus `.sig`/`.pem`) mapping each server
to its published manifest digest; use those digests with `--image-digest` or the
`image_digest` policy/spec field for reproducible pinning.

Verify a downloaded checksum file:

```bash
cosign verify-blob \
  --certificate mcp-box_<version>_checksums.txt.pem \
  --signature mcp-box_<version>_checksums.txt.sig \
  --certificate-identity-regexp '^https://github\.com/lowcache/mcp-box/\.github/workflows/release\.yml@refs/tags/v.*$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  mcp-box_<version>_checksums.txt
sha256sum -c mcp-box_<version>_checksums.txt
```

Verify a published image:

```bash
mcp-box verify sqlite
```

`mcp-box verify` runs `cosign verify` against the publish workflow identity
(`https://github.com/lowcache/mcp-box/.github/workflows/publish-images.yml@refs/tags/v*`
or `@refs/heads/main` for manually dispatched backfills) and the GitHub OIDC issuer.
