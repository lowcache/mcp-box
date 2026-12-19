# Pre-Packaged Sandboxes

| Server Name | Language | Included Utilities | Network Mode | Primary Purpose |
| :--- | :--- | :--- | :--- | :--- |
| **`sqlite`** | Python | `sqlite3` CLI, `fastmcp` SDK | `none` | High-performance, isolated database querying. |
| **`shell`** | Python | `bash`, `ripgrep`, `fd`, `git`, `curl`, `jq`, `sqlite`, `tar` | `none` | Safe, sandboxed script running and file operations. |
| **`filesystem`** | Node.js | `ripgrep`, `fd`, `git` | `none` | Scoped filesystem read/write and code searching. |
| **`git`** | Python | `git` | `none` | Read-only Git inspection (`status`, `log`, `diff`, `show`, `branches`). |
| **`fetch`** | Python | `curl`, in-container SSRF egress guard | `bridge` | Safe, isolated web fetching and scraping. |

## Server notes

- **`sqlite`**: `read_query` uses a read-only SQLite connection (`mode=ro` + `query_only`);
  `write_query` commits explicitly and reports per-query change counts. `--db` selects the
  database path.
- **`shell`**: commands run through bash with a 60-second timeout, process-group cleanup, and a
  1 MiB per-stream output cap. Workspace directory is `/workspace` when mounted, otherwise
  `/tmp`.
- **`git`**: read-only tools only (`git_status`, `git_log`, `git_diff`, `git_show`,
  `git_branches`); paths are constrained to the repository workspace and revisions are
  validated.
- **`fetch`**: uses `bridge` networking by design, but the entrypoint launches
  `mcp-server-fetch` through an in-container proxy that resolves each destination once, rejects
  private/loopback/link-local/reserved/cloud-metadata addresses, allows only TCP 80/443, and
  connects to the validated IP directly. This blocks common SSRF and metadata-theft paths; it is
  not a general-purpose HTTP firewall.
- **Networked profiles**: only `none` and `bridge` are accepted; all non-`fetch` sandboxes
  default to `none`.
