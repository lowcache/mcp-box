"""Read-only Git inspection tools for the sandboxed git MCP server."""

import os
import re
import subprocess

from mcp.server.fastmcp import FastMCP

mcp = FastMCP("git-sandbox")

REPO_DIR = os.getenv("GIT_REPO_DIR", "/workspace")
COMMAND_TIMEOUT_SECONDS = 30
MAX_OUTPUT_BYTES = 256 * 1024
REV_PATTERN = re.compile(r"^[A-Za-z0-9._/~^@{}+-]+$")


def _cap(data):
    encoded = data.encode("utf-8", errors="replace")
    if len(encoded) <= MAX_OUTPUT_BYTES:
        return data
    return encoded[:MAX_OUTPUT_BYTES].decode("utf-8", errors="replace") + "\n[output truncated]"


def _resolve_path(path):
    if not path:
        return ""
    base = os.path.realpath(REPO_DIR)
    target = os.path.realpath(os.path.join(base, path))
    if target != base and not target.startswith(base + os.sep):
        raise ValueError("path escapes the repository workspace")
    return os.path.relpath(target, base)


def _run_git(args):
    try:
        res = subprocess.run(
            ["git"] + args,
            capture_output=True,
            text=True,
            timeout=COMMAND_TIMEOUT_SECONDS,
            cwd=REPO_DIR,
        )
    except FileNotFoundError:
        return "Error: git is not installed in the sandbox."
    except subprocess.TimeoutExpired:
        return f"Error: git command timed out after {COMMAND_TIMEOUT_SECONDS} seconds."
    out = ""
    if res.stdout:
        out += f"STDOUT:\n{_cap(res.stdout)}\n"
    if res.stderr:
        out += f"STDERR:\n{_cap(res.stderr)}\n"
    if not res.stdout and not res.stderr:
        out += "Command produced no output.\n"
    out += f"Exit Code: {res.returncode}"
    return out


@mcp.tool()
def git_status() -> str:
    """Show the working tree status (short) and current branch."""
    return _run_git(["status", "--short", "--branch"])


@mcp.tool()
def git_log(limit: int = 20) -> str:
    """Show recent commit history (limit 1-200)."""
    if not isinstance(limit, int) or limit < 1 or limit > 200:
        return "Error: limit must be an integer between 1 and 200."
    return _run_git(["log", "--oneline", "--no-color", "-n", str(limit)])


@mcp.tool()
def git_diff(staged: bool = False, path: str = "") -> str:
    """Show working tree or staged diff, optionally scoped to a repository path."""
    try:
        rel = _resolve_path(path)
    except ValueError as exc:
        return f"Error: {exc}"
    args = ["diff", "--no-ext-diff", "--no-color"]
    if staged:
        args.append("--cached")
    if rel:
        args += ["--", rel]
    return _run_git(args)


@mcp.tool()
def git_show(rev: str = "HEAD") -> str:
    """Show a commit, tag, or tree object (no pager)."""
    if not rev or rev.startswith("-") or not REV_PATTERN.match(rev):
        return "Error: invalid revision."
    return _run_git(["show", "--no-color", rev])


@mcp.tool()
def git_branches() -> str:
    """List local and remote-tracking branches."""
    return _run_git(["branch", "--all", "--no-color"])


if __name__ == "__main__":
    mcp.run()
