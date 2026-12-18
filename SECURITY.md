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

Documented caveats:

- Environment variables passed with `-e` or `--env-file` are visible to the
  local Docker daemon (`docker inspect`). `--env-file` avoids putting values in
  shell history and process arguments, but is not a secret store.
- A compromised Docker daemon or host kernel is outside the model.
- Image builds via Nix use the repository's flake lock; published GHCR images
  are version-tagged and signed, but signatures must be verified explicitly
  (`mcp-box verify <server>` or `cosign verify`).

## Verifying releases and images

Release checksums and container images are signed keylessly via Sigstore
cosign and GitHub OIDC. A release publishes `mcp-box_<version>_checksums.txt`
plus `.sig` and `.pem` assets, SBOMs for each binary, and GitHub build-provenance
attestations.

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
(`https://github.com/lowcache/mcp-box/.github/workflows/publish-images.yml@refs/tags/v*`)
and the GitHub OIDC issuer.
