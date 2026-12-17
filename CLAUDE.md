# mcp-box — Project Scope

**What it is:** A portable Go CLI that launches turnkey, immutable, strictly-isolated Docker
sandboxes for Model Context Protocol (MCP) servers, so an AI agent's tool execution cannot reach
the host filesystem, configs, or private keys.

**Core design (verified in `src/go/main.go`):**
- Go CLI wraps `docker run` with a hardened flag set: `--read-only`, `--cap-drop=ALL`,
  `--security-opt no-new-privileges:true`, `--network none` by default (`bridge` only for `fetch`),
  tmpfs `/tmp` + `/run`, host UID/GID mapping (`-u $(id -u):$(id -g)`), scoped `--workspace` bind mount.
- Image acquisition fallback: if `nix` is present -> `nix build .#<server>` and `docker load`;
  if `nix` is absent -> `docker pull ghcr.io/lowcache/mcp-box-<server>` then tag locally.
  => Nix is OPTIONAL for end users (Docker-only path exists). This is the key "Nix is niche" mitigation.
- Commands: `build`, `run`, `list`, `config` (emits paste-ready claude_desktop_config.json), `help`.

**Pre-packaged sandboxes:** `sqlite` (Python/FastMCP), `shell` (Python/FastMCP), `filesystem`
(Node official), `fetch` (Node official). Sources under `src/{sqlite,shell,sh,go}`.

**Repo facts:** remote `git@github.com:lowcache/mcp-box.git`; release automation via GoReleaser
(`.goreleaser.yaml`, incl. darwin cross-compile) + GitHub Actions. Located at `/home/lowcache/CodeRepo/mcp-box`.

**Why this repo matters (strategy):** strong, on-trend positioning (AI-agent sandboxing) and clean
execution, but currently 1 star — a DISTRIBUTION failure, not a quality or Nix-niche failure. The
work to do is launch-readiness + an actual launch, not a rewrite. See `.memory/todo.md`.

## Memory System (this dir)
- `CLAUDE.md` (this file) — read first.
- `.memory/{state,decisions,mistakes,todo}.md` — see global ~/.claude/CLAUDE.md for the rules.
- Write decisions to `.memory/decisions.md` THE MOMENT they're made (lesson learned the hard way).
