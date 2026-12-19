# mcp-box

[![CI](https://github.com/lowcache/mcp-box/actions/workflows/ci.yml/badge.svg)](https://github.com/lowcache/mcp-box/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8.svg)](src/go/go.mod)

![mcp-box sandbox demo](docs/demo.gif)

**Your AI agent's tools run with your permissions.** `mcp-box` puts every MCP server inside a
locked-down, immutable sandbox with a read-only root filesystem, dropped capabilities, scoped
workspaces, resource limits, and default-deny networking. Only the folders you mount are
writable; the rest of your host stays out of reach.

It is a single portable Go binary. Nix is optional for deterministic image builds; without Nix
it pulls version-matched OCI images from GHCR and applies the same isolation model.

> The boringly reliable way to run MCP servers safely: inspectable, reproducible, and default-deny by design.

## Quickstart

```bash
# 1. Install (Linux/macOS; checksum-verified; see docs/installation.md for alternatives)
curl -fsSL https://raw.githubusercontent.com/lowcache/mcp-box/main/scripts/install.sh | bash

# 2. Prove the sandbox holds — this write MUST fail
mcp-box run shell --workspace /tmp/demo --entrypoint bash -- -c 'touch /etc/naughty'

# 3. Wire it into your AI client (prints paste-ready config)
mcp-box config sqlite --workspace /abs/path/to/workspace
```

## What you get

- **Container boundary hardening**: read-only root, `--cap-drop=ALL`,
  `no-new-privileges`, `noexec,nosuid,nodev` tmpfs for `/tmp` and `/run`, host UID/GID mapping,
  pids/memory/CPU limits, and `none` networking by default.
- **Curated sandboxes**: `sqlite`, `shell`, `filesystem`, `git`, and `fetch` (the only networked
  profile, with an in-container SSRF guard that blocks private/metadata targets).
- **Policy and audit**: profiles, strict JSON policy files, tool allow/deny/approval hooks,
  read-only workspaces, file-based secrets, and an append-only JSONL audit log.
- **Verifiable releases**: versioned images, cosign signatures, SBOMs, build provenance, image
  digest pinning, and per-release signed digest manifests.
- **Operational commands**: `doctor`, `ps`, `inspect`, `logs`, `audit`, `prune`, `verify`,
  `digest`, `pull`, `update`, and multi-server `config --spec`.
- **Optional stronger runtimes**: engine override via `MCP_BOX_ENGINE` (e.g. rootless Podman)
  and runtime passthrough via `--runtime` (e.g. gVisor `runsc`).

## Documentation

- [Installation and dependencies](docs/installation.md)
- [CLI reference and policy/audit/tool guards](docs/cli-reference.md)
- [AI client integration and multi-server specs](docs/integration.md)
- [Security hardening controls](docs/hardening.md)
- [Pre-packaged sandboxes](docs/sandboxes.md)
- [Threat model and security audit checks](docs/threat-model.md)
- [Operations and verification](docs/operations.md)
- [Architecture](docs/architecture.md)
- [Roadmap](docs/roadmap.md)
- [Direct microVM backend adoption plan](docs/microvm-backend-plan.md)
- [Security policy and release verification](SECURITY.md)

**Further reading:** [Why MCP servers need isolation](https://volatilecache.tech/posts/why-mcp-servers-need-isolation/).

## License

MIT — see [LICENSE](LICENSE).
