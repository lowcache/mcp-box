# Architecture

`mcp-box` is a single portable Go binary that launches turnkey, immutable, strictly isolated
sandboxes for Model Context Protocol (MCP) servers. It uses Nix for deterministic image builds
when present, but Nix is entirely optional: without Nix it pulls the same version-matched OCI
images from `ghcr.io/lowcache` and runs them under the same container isolation model.

> Same server, same hardening, same sandbox boundary — only the image source changes.

## Diagram

```mermaid
graph TD
    subgraph Host [Host Environment]
        Agent[AI Agent / Claude Desktop] <-->|stdio piping| CLI[mcp-box CLI]
        CLI -->|Checks for Nix| NixDetect{Nix Installed?}

        NixDetect -->|Yes: Source Flow| NixBuild[nix build .#server]
        NixBuild -->|Stream tarball| DockerLoad[docker load]

        NixDetect -->|No: Registry Flow| DockerPull[docker pull ghcr.io]
        DockerPull -->|Tag locally| DockerLoad

        DockerLoad -->|Loads image| Docker[Docker Engine / compatible engine]
    end

    subgraph Sandbox [Docker Sandbox]
        Server[MCP Server]
        Tools[Isolated Tools: git, rg, sqlite3, curl]
        Workspace[Mounted Workspace: /workspace]
    end

    Docker -->|spawns with strict isolation| Sandbox
    CLI <-->|stdio piping| Server
```

## Image acquisition flows

- **Nix flow:** if Nix is on `PATH`, `mcp-box` builds the OCI image for the CLI version (or the
  local checkout during development), loads it into the engine, and tags it for the CLI
  version. If the local build fails, it falls back to the registry.
- **Registry flow:** if Nix is absent or the build fails, `mcp-box` pulls the version-matched
  multi-arch image from `ghcr.io/lowcache/mcp-box-<server>:<version>` and tags it locally.
- `mcp-box pull <server>` and `mcp-box update <server>` refresh the image explicitly.
- `--image-digest sha256:...` (or `image_digest` in policy/spec files) makes `run` fail closed if
  the local image does not match the expected image id or repo digest.

## Engine and runtime boundary

The default container CLI is `docker`; `MCP_BOX_ENGINE` selects a compatible CLI such as
`podman` for rootless setups. `--runtime` passes a container runtime name through (for example
`runsc` for gVisor or a Kata/Firecracker runtime exposed by the engine). `mcp-box doctor` lists
available runtimes.

## Related documents

- [Threat model and security audit checks](threat-model.md)
- [CLI reference](cli-reference.md)
- [Operations and verification](operations.md)
- [Direct microVM backend adoption plan](microvm-backend-plan.md)
