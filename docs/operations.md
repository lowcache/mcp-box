# Operations and Verification

## Basic usage

```bash
./mcp-box help
./mcp-box list
./mcp-box version
```

Launch a server interactively:

```bash
./mcp-box run sqlite --workspace /tmp/sandbox-db -- --db /workspace/test.db
```

## Build and update images

Rebuild locally with Nix, or explicitly refresh the published image:

```bash
./mcp-box build sqlite
./mcp-box pull sqlite
./mcp-box update sqlite
```

## Inspect and verify a running sandbox

```bash
./mcp-box doctor
./mcp-box ps              # or: ps --all
./mcp-box inspect <id>    # container id/name from ps
./mcp-box logs <id> --tail 50
./mcp-box audit --tail 50
./mcp-box verify sqlite   # requires cosign; checks the published image signature
./mcp-box prune           # dry run; add --force to remove stale local tags
```

Release checksums, SBOMs (`.spdx.json`), build-provenance attestations, signed image digest
manifests (`mcp-box_<version>_image_digests.json`), and cosign signature/certificate assets are
attached to each GitHub release. See [SECURITY.md](../SECURITY.md) for verification commands.

`mcp-box doctor` reports the selected engine, available runtimes (for `--runtime`), Nix/cosign
availability, and local image presence. Set `MCP_BOX_ENGINE=podman` for rootless Podman or another
compatible CLI.

For release status and future work, see [Roadmap](roadmap.md).
