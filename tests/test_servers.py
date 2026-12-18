#!/usr/bin/env python3
"""Standard-library unit tests for the packaged MCP servers and fetch guard."""

import importlib.util
import json
import os
import socket
import sys
import tempfile
import threading
import time
import types
import unittest

sys.dont_write_bytecode = True

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def _install_mcp_stub():
    mcp = types.ModuleType("mcp")
    server = types.ModuleType("mcp.server")
    fastmcp = types.ModuleType("mcp.server.fastmcp")

    class FastMCP:
        def __init__(self, name):
            self.name = name

        def tool(self):
            return lambda fn: fn

        def run(self):
            pass

    fastmcp.FastMCP = FastMCP
    sys.modules["mcp"] = mcp
    sys.modules["mcp.server"] = server
    sys.modules["mcp.server.fastmcp"] = fastmcp


def _load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


_install_mcp_stub()
sqlite_server = _load(os.path.join(ROOT, "src", "sqlite", "server.py"), "sqlite_server")
shell_server = _load(os.path.join(ROOT, "src", "shell", "server.py"), "shell_server")
guard_proxy = _load(os.path.join(ROOT, "src", "fetch", "guard_proxy.py"), "guard_proxy")
git_server = _load(os.path.join(ROOT, "src", "git", "server.py"), "git_server")


class SQLiteServerTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        sqlite_server.DB_PATH = os.path.join(self.tmp.name, "test.db")

    def tearDown(self):
        self.tmp.cleanup()

    def test_write_and_read(self):
        out = sqlite_server.write_query("CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT)")
        self.assertIn("Total changes: 0", out)
        out = sqlite_server.write_query("INSERT INTO users(name) VALUES ('alice')")
        self.assertIn("Total changes: 1", out)
        out = sqlite_server.write_query("INSERT INTO users(name) VALUES ('bob')")
        self.assertIn("Total changes: 1", out)
        out = sqlite_server.read_query("SELECT name FROM users ORDER BY name")
        self.assertIn("alice", out)
        self.assertIn("bob", out)
        self.assertEqual(sqlite_server.list_tables(), "Tables:\n- users")

    def test_read_query_cannot_write_with_cte(self):
        sqlite_server.write_query("CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT)")
        sqlite_server.write_query("INSERT INTO users(name) VALUES ('alice')")
        out = sqlite_server.read_query("WITH x AS (SELECT 1) DELETE FROM users")
        self.assertIn("readonly", out.lower())
        self.assertIn("alice", sqlite_server.read_query("SELECT name FROM users"))

    def test_read_query_rejects_non_select_prefix(self):
        out = sqlite_server.read_query("INSERT INTO users(name) VALUES ('x')")
        self.assertIn("only allows SELECT", out)

    def test_describe_table_handles_injection_shape(self):
        sqlite_server.write_query("CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT)")
        out = sqlite_server.describe_table("users); DROP TABLE users;--")
        self.assertIn("does not exist", out)
        self.assertEqual(sqlite_server.list_tables(), "Tables:\n- users")
        schema = sqlite_server.describe_table("users")
        self.assertIn("id | INTEGER", schema)
        self.assertIn("name | TEXT", schema)

    def test_missing_db_read_errors_without_creating(self):
        sqlite_server.DB_PATH = os.path.join(self.tmp.name, "missing.db")
        out = sqlite_server.read_query("SELECT 1")
        self.assertIn("Error executing read query", out)
        self.assertFalse(os.path.exists(sqlite_server.DB_PATH))


class ShellServerTests(unittest.TestCase):
    def setUp(self):
        self._timeout = shell_server.COMMAND_TIMEOUT_SECONDS
        self._cap = shell_server.MAX_OUTPUT_BYTES

    def tearDown(self):
        shell_server.COMMAND_TIMEOUT_SECONDS = self._timeout
        shell_server.MAX_OUTPUT_BYTES = self._cap

    def test_background_child_does_not_hang(self):
        start = time.monotonic()
        out = shell_server.run_command("sleep 5 & echo started")
        elapsed = time.monotonic() - start
        self.assertLess(elapsed, 3.0)
        self.assertIn("started", out)
        self.assertIn("Exit Code: 0", out)

    def test_timeout_kills_process_group(self):
        shell_server.COMMAND_TIMEOUT_SECONDS = 1
        start = time.monotonic()
        out = shell_server.run_command("sleep 5")
        elapsed = time.monotonic() - start
        self.assertIn("timed out after 1 seconds", out)
        self.assertLess(elapsed, 4.0)

    def test_output_is_truncated(self):
        shell_server.MAX_OUTPUT_BYTES = 20
        out = shell_server.run_command("printf '%s' " + "x" * 200)
        self.assertIn("[output truncated]", out)
        self.assertLess(out.count("x"), 100)

    def test_nonzero_exit_reported(self):
        out = shell_server.run_command("exit 3")
        self.assertIn("Exit Code: 3", out)


class FetchGuardTests(unittest.TestCase):
    def test_public_ip_classification(self):
        for public in ("93.184.216.34", "1.1.1.1", "2606:4700:4700::1111"):
            self.assertTrue(guard_proxy.is_public_ip(public), public)
        for blocked in (
            "127.0.0.1",
            "10.0.0.1",
            "172.16.0.1",
            "192.168.1.1",
            "169.254.169.254",
            "100.100.100.200",
            "0.0.0.0",
            "::1",
            "fe80::1",
            "::ffff:127.0.0.1",
        ):
            self.assertFalse(guard_proxy.is_public_ip(blocked), blocked)

    def test_parse_authority(self):
        self.assertEqual(guard_proxy.parse_authority("example.com:443", 80), ("example.com", 443))
        self.assertEqual(guard_proxy.parse_authority("example.com", 80), ("example.com", 80))
        self.assertEqual(guard_proxy.parse_authority("[::1]:443", 80), ("::1", 443))
        for bad in ("", "::1", "[::1", "host:notaport"):
            with self.assertRaises(PermissionError):
                guard_proxy.parse_authority(bad, 80)

    def _start_proxy(self):
        listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        listener.bind(("127.0.0.1", 0))
        listener.listen(16)
        port = listener.getsockname()[1]
        thread = threading.Thread(target=guard_proxy.serve_on_socket, args=(listener,), daemon=True)
        thread.start()
        self.addCleanup(listener.close)
        return port

    def _request(self, port, payload):
        with socket.create_connection(("127.0.0.1", port), timeout=5) as conn:
            conn.sendall(payload)
            return conn.recv(4096)

    def test_connect_blocks_loopback(self):
        port = self._start_proxy()
        response = self._request(port, b"CONNECT 127.0.0.1:443 HTTP/1.1\r\nHost: 127.0.0.1:443\r\n\r\n")
        self.assertTrue(response.startswith(b"HTTP/1.1 403"), response)

    def test_http_blocks_metadata_address(self):
        port = self._start_proxy()
        response = self._request(
            port,
            b"GET http://169.254.169.254/latest/meta-data/ HTTP/1.1\r\nHost: 169.254.169.254\r\n\r\n",
        )
        self.assertTrue(response.startswith(b"HTTP/1.1 403"), response)

    def test_connect_blocks_non_web_port(self):
        port = self._start_proxy()
        response = self._request(port, b"CONNECT 93.184.216.34:22 HTTP/1.1\r\nHost: 93.184.216.34:22\r\n\r\n")
        self.assertTrue(response.startswith(b"HTTP/1.1 403"), response)


class GitServerTests(unittest.TestCase):
    def setUp(self):
        import subprocess

        self.tmp = tempfile.TemporaryDirectory()
        self.repo = self.tmp.name
        subprocess.run(["git", "init", "-q", self.repo], check=True)
        subprocess.run(["git", "-C", self.repo, "config", "user.email", "test@example.com"], check=True)
        subprocess.run(["git", "-C", self.repo, "config", "user.name", "Test"], check=True)
        with open(os.path.join(self.repo, "hello.txt"), "w") as f:
            f.write("hello\n")
        subprocess.run(["git", "-C", self.repo, "add", "hello.txt"], check=True)
        subprocess.run(["git", "-C", self.repo, "commit", "-q", "-m", "initial commit"], check=True)
        self._old_repo = git_server.REPO_DIR
        git_server.REPO_DIR = self.repo

    def tearDown(self):
        git_server.REPO_DIR = self._old_repo
        self.tmp.cleanup()

    def test_status_log_branches(self):
        status = git_server.git_status()
        self.assertIn("## ", status)
        with open(os.path.join(self.repo, "new.txt"), "w") as f:
            f.write("new\n")
        self.assertIn("new.txt", git_server.git_status())
        self.assertIn("initial commit", git_server.git_log(5))
        self.assertIn("Error: limit", git_server.git_log(0))
        branches = git_server.git_branches().lower()
        self.assertTrue("main" in branches or "master" in branches)

    def test_diff_show_and_traversal(self):
        with open(os.path.join(self.repo, "hello.txt"), "w") as f:
            f.write("changed\n")
        self.assertIn("changed", git_server.git_diff())
        self.assertIn("hello", git_server.git_show("HEAD"))
        self.assertIn("Error: invalid revision", git_server.git_show("--help"))
        self.assertIn("Error", git_server.git_diff(path="../../etc/passwd"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
