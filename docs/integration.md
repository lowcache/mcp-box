# Integration with AI Clients

`mcp-box config <server>` prints a ready-to-paste config block with an absolute path to the
binary and optional `--workspace <path>`. Default output targets Claude Desktop / Claude Code
(`mcpServers` shape); `--client cursor` and `--client vscode` emit the matching config shape.

```bash
./mcp-box config sqlite --workspace /abs/path/to/workspace
./mcp-box config filesystem --client vscode --workspace /abs/path/to/workspace
```

## Multi-server config specs

Pass a strict JSON spec to `config --spec` to generate a multi-server client config:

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

Spec server entries support `type`, `workspace` (relative to the spec file), `profile`,
`workspace_readonly`, `network`, `env`, `secrets`, `pids_limit`, `memory`, `cpus`, `runtime`,
`image_digest`, `allow_tools`, `deny_tools`, `approve_tools`, `approval_hook`, and `args`.
Aliases become `mcp-box-<alias>` entries; unknown fields/types/values are rejected.

## Digest pinning

Copy an image digest with `mcp-box digest <server>`, then pin it via `--image-digest
sha256:...` or the policy/spec `image_digest` field. `run` fails closed on mismatch.

## Claude Code (CLI)

Claude Code does not use `claude_desktop_config.json`. Add the server with one command — note
the nested `--` (the first separates `claude`'s flags from the subprocess; the second is
consumed by `mcp-box` to forward server args):

```bash
# user scope (available in every project); drop -s user for the current project only
claude mcp add -s user mcp-box-sqlite -- \
  mcp-box run sqlite --workspace /abs/path/to/workspace -- --db /workspace/db.sqlite
```

Or commit a shareable config to your repo by dropping the `mcp-box config` JSON block into a
project-root `.mcp.json` (it uses the exact `{"mcpServers": …}` shape that `config` emits).

Verify with `claude mcp list`.

## Claude Desktop

Paste the `config` block into `claude_desktop_config.json`. Its location is OS-specific:

| OS | Path |
| :--- | :--- |
| macOS | `~/Library/Application Support/Claude/claude_desktop_config.json` |
| Windows | `%APPDATA%\Claude\claude_desktop_config.json` |
| Linux | `~/.config/Claude/claude_desktop_config.json` |

## Cursor and VS Code

- Cursor: `--client cursor` emits the `.cursor/mcp.json` shape.
- VS Code: `--client vscode` emits the `.vscode/mcp.json` shape (`servers` map with `type:
  "stdio"`).
