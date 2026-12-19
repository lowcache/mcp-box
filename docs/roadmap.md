# Roadmap

## Delivered

- **`ps` / `inspect` / `logs`** for live sandbox inspection (containers are labeled
  `mcp-box.managed=true`)
- **`doctor`** for engine/Nix/cosign/local-image/runtime diagnostics
- **`prune`** with dry-run default and `--force` to remove old local image tags
- **Multi-server spec configs** (`config --spec`), image digest pinning (`digest` +
  `--image-digest`), signed per-version image digest manifests, and a checksum-verifying install
  script
- **`git` curated sandbox** with read-only inspection tools (in addition to sqlite, shell,
  filesystem, fetch)
- **Signed releases and images**: keyless cosign signatures, SBOMs, build provenance, and
  `mcp-box verify <server>`
- **Fetch SSRF guard** for the default networked profile
- **Policy profiles** (`readonly`, `dev`, `trusted`, `internet-off`, `internet-on`), strict JSON
  policy files, read-only workspaces, and optional `--runtime` passthrough (list runtimes with
  `doctor`)
- **Tool policy proxy**: `allow_tools` / `deny_tools` filtering and `approve_tools` with an
  external approval hook
- **File-based secrets**: `--secret KEY=HOSTPATH` mounts a host file read-only at
  `/run/secrets/KEY` and sets `KEY_FILE` (value not placed in container env metadata)
- **Append-only JSONL audit log** with `mcp-box audit [--tail N]`
- **Rootless engine override** via `MCP_BOX_ENGINE` (e.g. `podman`)
- **Windows cross-compiled release assets** (`mcp-box-windows-{amd64,arm64}.exe` from the next
  tagged release)

## Planned

- **Embedded per-version digest verification in the CLI** (signed digest manifests are now
  published per release)
- **Dedicated microVM backend** (runtime passthrough such as gVisor/Kata is available today; see
  [the direct microVM backend adoption plan](microvm-backend-plan.md))
- **Secret rotation/redaction tooling** beyond read-only file mounts
