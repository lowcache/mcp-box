# Threat Model and Security Audit

`mcp-box` reduces the blast radius of a compromised or buggy MCP server; it is not a claim of
escape-proof isolation. The goal is least privilege and default-deny: a server sees only the
workspace you mount, gets no network unless its profile opts in, and runs with dropped
capabilities under your host UID — so a bad or prompt-injected tool call is bounded to what you
explicitly granted. Docker (or another selected engine/runtime) is the enforcement boundary, with
its normal caveats. This is built to contain misbehaving and untrusted servers, not to withstand
a determined kernel-level container escape.

Further reading: [Why MCP servers need isolation](https://volatilecache.tech/posts/why-mcp-servers-need-isolation/).

## Security audit checks

You can audit the sandbox boundary directly by overriding the container command with
`--entrypoint bash -- -c '...'`. These checks prove the boundary itself, not just the MCP server
running inside it. The hardening (read-only root, no network, dropped capabilities, host UID
mapping) applies to any process in the box:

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
4. **Host UID/GID mapping** — the process is you, not root:
   ```bash
   ./mcp-box run shell --entrypoint bash -- -c 'id'
   # => uid=<your uid> gid=<your gid> ...   (files in /workspace are owned by you)
   ```

`scripts/smoke.sh` automates these checks plus pids/memory/CPU/read-only limits and secret
non-leakage assertions. See [SECURITY.md](../SECURITY.md) for vulnerability reporting, supported
versions, image-signature verification, and caveats.
