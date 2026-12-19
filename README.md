# mcp-box

[![CI](https://github.com/lowcache/mcp-box/actions/workflows/ci.yml/badge.svg)](https://github.com/lowcache/mcp-box/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8.svg)](src/go/go.mod)

![mcp-box sandbox demo](docs/demo.gif)

**Your AI agent's tools run with your permissions.** When an MCP server can call `run_command` or write files, 
a buggy prompt or a malicious instruction can reach your home directory, your SSH keys, and your cloud credentials. 
`mcp-box` puts every MCP server inside a locked-down Docker sandbox with a read-only root filesystem, explicit writable mounts, 
dropped Linux capabilities, and per-profile network policy. Only the folders you mount are writable; the rest of your host stays out of reach.

> ### mcp-box is the boringly reliable way to run MCP servers safely: inspectable, reproducible, and default-deny by design.

**mcp-box** is a single, portable **Go** binary that launches turnkey, immutable, strictly-isolated
container sandboxes for Model Context Protocol (MCP) servers. Nix is used for deterministic image builds 
when present, but it is **entirely optional**. Without Nix, `mcp-box` pulls the same version-matched OCI images
from GHCR and runs them under the same Docker isolation model. Docker is the only hard requirement.

> ### Same server, same hardening, same sandbox boundary — only the image source changes.

**Further reading:** [Why MCP servers need isolation](https://infernalcode.com/posts/why-mcp-servers-need-isolation/) — the threat model in depth.


## Security Audit Checks

You can audit the sandbox boundary directly by overriding the container command with --entrypoint bash -- -c '...'. 
These checks prove the boundary itself, not just the MCP server running inside it. 
The hardening (read-only root, no network, dropped capabilities, host UID mapping) applies to *any* process in the box:

1. **Read-only filesystem** — writes outside `/workspace` are rejected:
   ```bash
   ./mcp-box run shell --entrypoint bash -- -c 'touch /etc/naughty'
   # => touch: cannot touch '/etc/naughty': Read-only file system   (exit 1)
   ```
2. **Network isolation** — with the default `--network none`, DNS/egress fail:
   ```bash
   ./mcp-box run shell --entrypoint bash -- -c 'curl -I https://google.com'
   # => curl: (6) Could not resolve host: google.com               (exit 6)
   ```
3. **No privilege escalation** — `sudo` is not even present in the image:
   ```bash
   ./mcp-box run shell --entrypoint bash -- -c 'sudo -l'
   # => bash: line 1: sudo: command not found                       (exit 127)
   ```
4. **Host UID/GID mapping** — the process is *you*, not root:
   ```bash
   ./mcp-box run shell --entrypoint bash -- -c 'id'
   # => uid=<your uid> gid=<your gid> ...   (files in /workspace are owned by you)
   ```

---

## Threat Model

`mcp-box` reduces the blast radius of a compromised or buggy MCP server; it is not
a claim of escape-proof isolation. The goal is least privilege and default-deny: a
server sees only the workspace you mount, gets no network unless its profile opts
in, and runs with dropped capabilities under your host UID — so a bad or
prompt-injected tool call is bounded to what you explicitly granted. Docker is the
enforcement boundary, with Docker's normal caveats. This is built to contain
misbehaving and untrusted servers, not to withstand a determined kernel-level
container escape.

---

## Key Features

1. **Strict Sandboxing**:
   - **Immutable Root (`--read-only`)**: The entire root filesystem is mounted read-only.
   - **Transient State (`--tmpfs`)**: Writable spaces (`/tmp` and `/run`) exist solely in RAM and disappear once the container stops; both are `noexec,nosuid,nodev`.
   - **Zero Capabilities (`--cap-drop=ALL`)**: The running processes have no special Linux kernel capabilities.
   - **No Privilege Escalation (`no-new-privileges:true`)**: Prevents elevation to root inside the sandbox.
   - **Resource Bounds**: Every run applies defaults of 256 pids, 1 GiB memory, and 2 CPUs, overridable with `--pids-limit`, `--memory`, and `--cpus`.
   - **Per-Profile Network Policy**:
      - Most sandboxes default to `--network none`.
      - Networked profiles are explicit and opt-in, so a server only gets egress when its job genuinely requires it; only `none` and `bridge` are accepted.
      - The `fetch` profile is the exception by design: it uses `bridge` networking, but launches the fetch server through an in-container SSRF guard that rejects private, loopback, link-local, reserved, and cloud-metadata destinations and allows only TCP 80/443.
   - **Scoped Workspaces**: Only specifically mounted host directories (`--workspace`) are visible to the server at `/workspace`.
2. **Correct File Ownership**:
   - Containers run mapped to your host UID/GID (`-u $(id -u):$(id -g)`), ensuring that files written to mounted workspaces are owned by you (not `root`) and don't trigger host-side permission errors.
3. **Painless Integration**:
   - Built-in configuration generator (`mcp-box config <server>`) emits paste-ready configs for Claude Desktop/Claude Code (`.mcp.json`), Cursor (`.cursor/mcp.json`), and VS Code (`.vscode/mcp.json`), with optional `--workspace <path>`.
4. **Zero-Dependency Nix Autonomy**:
   - If Nix is installed, running a sandbox automatically triggers a local rebuild and load of the OCI image for the CLI version.
   - If Nix is absent (or the local build fails), `mcp-box` automatically falls back to pulling the pre-built, multi-arch OCI image matching its CLI version directly from the GitHub Container Registry (`ghcr.io/lowcache`), making Nix entirely optional for the end-user.
   - `mcp-box pull <server>` and `mcp-box update <server>` refresh the image explicitly.
5. **Operations and Verification**:
   - `mcp-box doctor`, `ps`, `inspect`, `logs`, `audit`, and `prune` cover local diagnostics, live sandbox inspection, lifecycle audit, and stale-image cleanup.
   - Policy profiles (`readonly`, `dev`, `trusted`, `internet-off`, `internet-on`), read-only workspaces, optional Docker runtime passthrough via `--runtime` (e.g. gVisor `runsc`), and an append-only JSONL audit log.
   - Published images are signed keylessly with cosign; `mcp-box verify <server>` checks the signature. Release checksums are signed and binaries carry build-provenance attestations and SPDX SBOMs.

---

## CLI Surface

`mcp-box` is designed to be inspectable, scriptable, and auditable.

- `mcp-box run <server>` — launch a sandboxed MCP server
- `mcp-box build <server>` — rebuild or refresh an OCI image
- `mcp-box pull <server>` — force-pull this CLI version's image from GHCR
- `mcp-box update <server>` — rebuild (if Nix is present) or pull this version's image
- `mcp-box verify <server>` — verify the published image signature with cosign
- `mcp-box config <server>` — print paste-ready client config
- `mcp-box config --spec <path>` — generate a multi-server client config from a JSON spec
- `mcp-box digest <server>` — print the local image id and repo digests for pinning
- `mcp-box doctor` — check Docker, Nix, cosign, and local images
- `mcp-box ps [--all]` — list running (or all) mcp-box containers
- `mcp-box inspect <container>` — inspect a running mcp-box container
- `mcp-box logs <container> [--tail N]` — show logs from a running mcp-box container
- `mcp-box audit [--tail N]` — show recent local audit-log events
- `mcp-box prune [--force]` — show (or remove) local images for other versions
- `mcp-box list` — list pre-configured MCP servers
- `mcp-box version` — print the mcp-box version
- `mcp-box help` — show the help menu

---

## Quickstart

```bash
# 1. Get the binary (Docker is the only dependency)
curl -sSL https://github.com/lowcache/mcp-box/releases/latest/download/mcp-box-linux-amd64 -o mcp-box
chmod +x mcp-box && mv mcp-box ~/.local/bin/

# 2. Prove the sandbox holds — this write MUST fail
mcp-box run shell --workspace /tmp/demo --entrypoint bash -- -c 'touch /etc/naughty'
# => touch: cannot touch '/etc/naughty': Read-only file system

# 3. Wire it into your AI client (paste the output into claude_desktop_config.json)
mcp-box config sqlite
```

---

## Pre-Packaged Sandboxes

| Server Name | Language | Included Utilities | Network Mode | Primary Purpose |
| :--- | :--- | :--- | :--- | :--- |
| **`sqlite`** | Python | `sqlite3` CLI, `fastmcp` SDK | `none` | High-performance, isolated database querying. |
| **`shell`** | Python | `bash`, `ripgrep`, `fd`, `git`, `curl`, `jq`, `sqlite`, `tar` | `none` | Safe, sandboxed script running and file operations. |
| **`filesystem`** | Node.js | `ripgrep`, `fd`, `git` | `none` | Scoped filesystem read/write and code searching. |
| **`git`** | Python | `git` | `none` | Read-only Git inspection (`status`, `log`, `diff`, `show`, `branches`). |
| **`fetch`** | Python | `curl`, in-container SSRF egress guard | `bridge` | Safe, isolated web fetching and scraping. |

---

## Operations, Verification, and Roadmap

Delivered:
- **`ps` / `inspect` / `logs`** for live sandbox inspection (containers are labeled `mcp-box.managed=true`)
- **`doctor`** for engine/Nix/cosign/local-image/runtime diagnostics
- **`prune`** with dry-run default and `--force` to remove old local image tags
- **Multi-server spec configs** (`config --spec`), image digest pinning (`digest` + `--image-digest`), signed per-version image digest manifests, and a checksum-verifying install script
- **`git` curated sandbox** with read-only inspection tools (in addition to sqlite, shell, filesystem, fetch)
- **Signed releases and images**: keyless cosign signatures, SBOMs, build provenance, and `mcp-box verify <server>`
- **Fetch SSRF guard** for the default networked profile
- **Policy profiles** (`readonly`, `dev`, `trusted`, `internet-off`, `internet-on`), strict JSON policy files, read-only workspaces, and optional `--runtime` passthrough (list runtimes with `doctor`)
- **Tool policy proxy**: `allow_tools` / `deny_tools` filtering and `approve_tools` with an external approval hook
- **File-based secrets**: `--secret KEY=HOSTPATH` mounts a host file read-only at `/run/secrets/KEY` and sets `KEY_FILE` (value not placed in container env metadata)
- **Append-only JSONL audit log** with `mcp-box audit [--tail N]`
- **Rootless engine override** via `MCP_BOX_ENGINE` (e.g. `podman`)
- **Windows cross-compiled release assets** (`mcp-box-windows-{amd64,arm64}.exe` from the next tagged release)

Planned:
- **Embedded per-version digest verification in the CLI** (signed digest manifests are now published per release)
- **Dedicated microVM backend** (runtime passthrough such as gVisor/Kata is available today)
- **Secret rotation/redaction tooling** beyond read-only file mounts

---

## Dependencies

Depending on your installation path, `mcp-box` has distinct dependency requirements:

*   **Runtime Boundary (All Users)**:
    - **Docker Engine** (Must be active and running locally on the host system).
*   **Local Image Building (Source Flow with Nix)**:
    - **Nix** (with experimental `flakes` and `nix-command` enabled).
*   **CLI Compilation (Source Flow with Go)**:
    - **Go** compiler v1.22 or higher (only required if building the executable from source without using Nix).
*   **Zero-Dependency Fallback Flow**:
    - **None**. The pre-compiled CLI binary runs standalone and automatically pulls the pre-built, multi-arch OCI images straight from GHCR into your local Docker daemon.

---

## Architecture

```mermaid
graph TD
    subgraph Host [Host Environment]
        Agent[AI Agent / Claude Desktop] <-->|stdio piping| CLI[mcp-box CLI]
        CLI -->|Checks for Nix| NixDetect{Nix Installed?}
        
        NixDetect -->|Yes: Source Flow| NixBuild[nix build .#server]
        NixBuild -->|Stream tarball| DockerLoad[docker load]
        
        NixDetect -->|No: Registry Flow| DockerPull[docker pull ghcr.io]
        DockerPull -->|Tag locally| DockerLoad
        
        DockerLoad -->|Loads image| Docker[Docker Engine]
    end
    
    subgraph Sandbox [Docker Sandbox]
        Server[MCP Server]
        Tools[Isolated Tools: git, rg, sqlite3, curl]
        Workspace[Mounted Workspace: /workspace]
    end
    
    Docker -->|spawns with strict isolation| Sandbox
    CLI <-->|stdio piping| Server
```

---

## Installation

Depending on your host environment, you can install and run `mcp-box` with three different avenues:

### Option A: Pre-built Go Binary (No Nix / Docker-only)
For systems that only have Docker installed:
1. **Install with the checksum-verifying script** (linux/darwin, amd64/arm64):
   ```bash
   curl -fsSL https://raw.githubusercontent.com/lowcache/mcp-box/main/scripts/install.sh | bash
   ```
   Or download the binary manually:
   ```bash
   curl -sSL https://github.com/lowcache/mcp-box/releases/latest/download/mcp-box-linux-amd64 -o mcp-box
   chmod +x mcp-box && mv mcp-box ~/.local/bin/
   ```
2. **Verify the release** (recommended): release checksums are signed keylessly with cosign; see [SECURITY.md](SECURITY.md) for the verification commands and SBOM/provenance assets.
*On first execution, `mcp-box` will automatically detect the absence of Nix and pull the pre-built OCI images from `ghcr.io/lowcache` into your local Docker daemon.*
*Windows binaries are cross-compiled for amd64/arm64 (`mcp-box-windows-<arch>.exe`); run them with Docker Desktop or use the Linux binary under WSL for Linux containers. The CLI has platform-specific UID mapping support.*

### Option B: From Source via Nix Flake (Nix/NixOS)
For systems running Nix/NixOS:
*   **Run directly without installing**:
    ```bash
    nix run github:lowcache/mcp-box -- list
    ```
*   **Install to your user profile**:
    ```bash
    nix profile install github:lowcache/mcp-box
    ```
*   **Declarative Installation (NixOS / Home Manager)**:
    Add the flake input and package to your configuration:
    ```nix
    # flake.nix inputs:
    inputs.mcp-box.url = "github:lowcache/mcp-box";
    
    # In systemPackages or home.packages:
    inputs.mcp-box.packages.${pkgs.system}.default
    ```
*On first execution, `mcp-box` will build the Go binary and OCI images purely from source and load them directly into your local Docker daemon.*

### Option C: Compile from Source (Go Compiler)
If you want to compile the CLI binary manually without Nix:
1. **Clone the repository**:
   ```bash
   git clone https://github.com/lowcache/mcp-box.git
   cd mcp-box
   ```
2. **Compile the binary** (the Go module lives in `src/go`):
   ```bash
   cd src/go
   go build -o ../../mcp-box .
   ```
*You can now run `./mcp-box` directly, which will pull OCI layers from the registry or build locally using Nix based on your host environment.*

---

## Usage Guide

### 1. Show Help & Supported Servers
```bash
./mcp-box help
./mcp-box list
./mcp-box version
```

### 2. Run a Sandbox Interactively
You can launch any server interactively to test its behavior and tools:
```bash
./mcp-box run sqlite --workspace /tmp/sandbox-db -- --db /workspace/test.db
```
Run options: `--profile <name>`, `--policy <path>`, `--workspace <path>`, `--workspace-readonly`, `--network <none|bridge>` (default `none`; `fetch` defaults to `bridge`), `--env KEY=VALUE`, `--env-file <path>`, `--secret KEY=HOSTPATH`, `--entrypoint <cmd>`, `--pids-limit <n>` (default 256), `--memory <size>` (default 1g), `--cpus <n>` (default 2), `--runtime <name>`, `--audit-log <path|off>`, `--allow-tools <a,b>`, `--deny-tools <a,b>`, `--approve-tools <a,b>`, `--approval-hook <cmd>`. `--env-file` accepts `KEY=VALUE` lines and `#` comments; values are still visible to the local Docker daemon via `docker inspect`.

`MCP_BOX_ENGINE=podman` selects a compatible container CLI (default `docker`), enabling rootless Podman setups.

#### Policy profiles, policy files, and tool guards

| Profile | Network | Workspace mount |
| :--- | :--- | :--- |
| `readonly` | `none` | read-only |
| `dev` | `none` | read-write |
| `trusted` | `bridge` | read-write |
| `internet-off` | `none` | read-write |
| `internet-on` | `bridge` | read-write |

An explicit `--network` overrides the profile's network; `--workspace-readonly` sets a read-only mount independently. `--runtime` passes a Docker runtime (for example `runsc` when gVisor is installed); `mcp-box doctor` lists the runtimes available to the current engine.

`--policy <path>` loads a strict JSON policy file (unknown fields are rejected). Precedence is CLI flags > policy file > profile > defaults. Relative `workspace` paths resolve against the policy file's directory.

```json
{
  "profile": "dev",
  "network": "none",
  "workspace": "./workspace",
  "workspace_readonly": false,
  "pids_limit": "256",
  "memory": "1g",
  "cpus": "2",
  "runtime": "runc",
  "audit_log": "off",
  "env": ["APP_ENV=prod"],
  "secrets": ["API_KEY=./secrets/api.key"],
  "allow_tools": ["run_command"],
  "deny_tools": ["delete_file"],
  "approve_tools": ["run_command"],
  "approval_hook": "scripts/approve.sh"
}
```

Tool policy is enforced by a stdio JSON-RPC proxy in the CLI: `tools/list` hides disallowed tools, and disallowed `tools/call` requests are rejected before reaching the server. `deny_tools` wins over `allow_tools`. Tools listed in `approve_tools` require `approval_hook` to exit 0 before the call is forwarded; the hook receives `{"server","tool","arguments"}` JSON on stdin and `MCP_BOX_SERVER`/`MCP_BOX_TOOL` in the environment (its output goes to stderr).

#### Audit log

Every `run` appends start/exit events (server, version, profile, policy, network, workspace, limits, runtime, tool-policy lists, exit code, duration) to `$XDG_STATE_HOME/mcp-box/audit.jsonl` (or `~/.local/state/mcp-box/audit.jsonl`). Override with `--audit-log <path>`, or disable with `--audit-log off` / `MCP_BOX_AUDIT_LOG=off`. View recent events with `mcp-box audit --tail 50`.

### 3. Build/Force-Update an OCI Image
Rebuild locally with Nix, or explicitly refresh the published image:
```bash
./mcp-box build sqlite
./mcp-box pull sqlite
./mcp-box update sqlite
```

### 4. Inspect and Verify a Running Sandbox
```bash
./mcp-box doctor
./mcp-box ps              # or: ps --all
./mcp-box inspect <id>    # container id/name from ps
./mcp-box logs <id> --tail 50
./mcp-box verify sqlite   # requires cosign; checks the published image signature
./mcp-box prune           # dry run; add --force to remove stale local tags
```

Release checksums, SBOMs (`.spdx.json`), build-provenance attestations, signed image digest manifests (`mcp-box_<version>_image_digests.json`), and cosign signature/certificate assets are attached to each GitHub release. See `SECURITY.md` for verification commands.

### 5. Integration with AI Clients

`mcp-box config <server>` prints a ready-to-paste config block (with an
absolute path to the binary and an optional `--workspace <path>`).
Default output targets Claude Desktop/Claude Code (`mcpServers` shape);
`--client cursor` and `--client vscode` emit the matching config shape.

```bash
./mcp-box config sqlite --workspace /abs/path/to/workspace
./mcp-box config filesystem --client vscode --workspace /abs/path/to/workspace
```

For multi-server client configs, pass a spec file to `config --spec`:

```json
{
  "servers": {
    "db": {"type": "sqlite", "workspace": "./data", "profile": "dev", "args": ["--db", "/workspace/app.db"]},
    "repo": {"type": "git", "workspace": "./repo", "profile": "readonly", "allow_tools": ["git_status", "git_log"]},
    "files": {"type": "filesystem", "workspace": "./src", "workspace_readonly": true}
  }
}
```

```bash
./mcp-box config --spec mcp-box.json --client claude
./mcp-box config --spec mcp-box.json --client vscode
```

Copy an image digest for pinning with `mcp-box digest <server>`, then pass it via `--image-digest sha256:...` or the policy/spec `image_digest` field.

#### Claude Code (CLI)

Claude Code does **not** use `claude_desktop_config.json`. Add the server with one
command — note the nested `--` (the first separates `claude`'s flags from the
subprocess; the second is consumed by `mcp-box` to forward server args):

```bash
# user scope (available in every project); drop -s user for the current project only
claude mcp add -s user mcp-box-sqlite -- \
  mcp-box run sqlite --workspace /abs/path/to/workspace -- --db /workspace/db.sqlite
```

Or, to commit a shareable config to your repo, drop the `mcp-box config` JSON block
straight into a project-root **`.mcp.json`** — it uses the exact `{"mcpServers": …}`
shape that `config` emits.

Verify with `claude mcp list`.

#### Claude Desktop

Paste the `config` block into `claude_desktop_config.json`. Its location is
OS-specific:

| OS | Path |
| :--- | :--- |
| macOS | `~/Library/Application Support/Claude/claude_desktop_config.json` |
| Windows | `%APPDATA%\Claude\claude_desktop_config.json` |
| Linux | `~/.config/Claude/claude_desktop_config.json` |

---

