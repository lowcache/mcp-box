# CLI Reference

`mcp-box` is designed to be inspectable, scriptable, and auditable.

## Commands

- `mcp-box run <server>` — launch a sandboxed MCP server
- `mcp-box build <server>` — rebuild or refresh an OCI image
- `mcp-box pull <server>` — force-pull this CLI version's image from GHCR
- `mcp-box update <server>` — rebuild (if Nix is present) or pull this version's image
- `mcp-box verify <server>` — verify the published image signature with cosign
- `mcp-box config <server>` — print paste-ready client config
- `mcp-box config --spec <path>` — generate a multi-server client config from a JSON spec
- `mcp-box digest <server>` — print the local image id and repo digests for pinning
- `mcp-box doctor` — check engine, Nix, cosign, local images, and runtimes
- `mcp-box ps [--all]` — list running (or all) mcp-box containers
- `mcp-box inspect <container>` — inspect a running mcp-box container
- `mcp-box logs <container> [--tail N]` — show logs from a running mcp-box container
- `mcp-box audit [--tail N]` — show recent local audit-log events
- `mcp-box prune [--force]` — show (or remove) local images for other versions
- `mcp-box list` — list pre-configured MCP servers
- `mcp-box version` — print the mcp-box version
- `mcp-box help` — show the help menu

## Run options

`mcp-box run <server> [options] -- [server args]`

- `-p, --profile <name>` — policy profile: `readonly`, `dev`, `trusted`, `internet-off`,
  `internet-on`
- `--policy <path>` — JSON policy file (CLI flags override policy fields)
- `-w, --workspace <path>` — host directory mounted at `/workspace` (default: none)
- `--workspace-readonly` — mount the workspace read-only
- `-n, --network <none|bridge>` — network mode (default: `none`; `fetch` defaults to `bridge`)
- `-e, --env KEY=VALUE` — environment variable (repeatable)
- `--env-file <path>` — read `KEY=VALUE` lines from a file (`#` comments allowed)
- `--secret KEY=HOSTPATH` — mount a host file read-only at `/run/secrets/KEY` and set
  `KEY_FILE`; value is not placed in container env metadata
- `--entrypoint <cmd>` — override the server command (debugging; args after `--` go to `<cmd>`)
- `--pids-limit <n>` — max processes/threads (default: 256)
- `--memory <size>` — memory limit, e.g. `512m` or `2g` (default: `1g`)
- `--cpus <n>` — CPU limit, e.g. `1.5` (default: `2`)
- `--runtime <name>` — engine runtime name, e.g. `runsc` (gVisor)
- `--image-digest <sha256:...>` — require the local image to match this digest
- `--audit-log <path|off>` — audit log path (default: XDG state dir)
- `--allow-tools <a,b>` — comma-separated tool allowlist (others hidden/blocked)
- `--deny-tools <a,b>` — comma-separated tool denylist (wins over allowlist)
- `--approve-tools <a,b>` — tools that require the approval hook before execution
- `--approval-hook <cmd>` — shell command for `approve-tools` (exit 0 allows)

Environment notes:

- `--env-file` accepts `KEY=VALUE` lines and `#` comments; values are still visible to the local
  engine daemon via `docker inspect`.
- `--secret` mounts the file read-only and sets `KEY_FILE=/run/secrets/KEY`; the secret value is
  not in container env metadata, though the host path is visible in mount metadata.
- `MCP_BOX_ENGINE=podman` selects a compatible container CLI (default `docker`).
- `MCP_BOX_AUDIT_LOG` overrides the audit log path (`off` disables).

## Policy profiles

| Profile | Network | Workspace mount |
| :--- | :--- | :--- |
| `readonly` | `none` | read-only |
| `dev` | `none` | read-write |
| `trusted` | `bridge` | read-write |
| `internet-off` | `none` | read-write |
| `internet-on` | `bridge` | read-write |

An explicit `--network` overrides the profile's network; `--workspace-readonly` sets a read-only
mount independently.

## Policy files

`--policy <path>` loads a strict JSON policy file (unknown fields and trailing data are
rejected). Precedence is **CLI flags > policy file > profile > defaults**. Relative `workspace`
and secret paths resolve against the policy file's directory.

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
  "image_digest": "sha256:<64 hex>",
  "audit_log": "off",
  "env": ["APP_ENV=prod"],
  "secrets": ["API_KEY=./secrets/api.key"],
  "allow_tools": ["run_command"],
  "deny_tools": ["delete_file"],
  "approve_tools": ["run_command"],
  "approval_hook": "scripts/approve.sh"
}
```

## Tool policy proxy

Tool policy is enforced by a stdio JSON-RPC proxy in the CLI before requests reach the sandbox:

- `tools/list` hides tools that are not allowed.
- Disallowed `tools/call` requests are rejected with a JSON-RPC error.
- `deny_tools` wins over `allow_tools`; if `allow_tools` is non-empty, unlisted tools are denied.
- Tools in `approve_tools` require `approval_hook` to exit 0 before the call is forwarded. The
  hook receives `{"server","tool","arguments"}` JSON on stdin and `MCP_BOX_SERVER` /
  `MCP_BOX_TOOL` in its environment; hook output goes to stderr.
- `approve_tools` and `approval_hook` must be set together.

## Audit log

Every `run` appends start/exit events to `$XDG_STATE_HOME/mcp-box/audit.jsonl` or
`~/.local/state/mcp-box/audit.jsonl`: time, event, server, version, profile, policy, network,
workspace, workspace read-only flag, limits, runtime, image, expected image digest, secret keys,
tool-policy lists, exit code, duration, and error. View recent events with `mcp-box audit --tail
50`. Disable with `--audit-log off` or `MCP_BOX_AUDIT_LOG=off`.

## Config options

`mcp-box config <server> [--workspace <path>] [--profile <name>] [--client claude|cursor|vscode]`

`mcp-box config --spec <path> [--client claude|cursor|vscode]`

See [Integration](integration.md) for examples and client paths.
