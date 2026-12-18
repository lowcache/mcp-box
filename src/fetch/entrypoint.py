#!/usr/bin/env python3
"""Start the SSRF guard proxy, then exec mcp-server-fetch through it."""

import os
import socket
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from guard_proxy import serve_on_socket


def main():
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    listener.bind(("127.0.0.1", 0))
    listener.listen(128)
    port = listener.getsockname()[1]

    proxy_pid = os.fork()
    if proxy_pid == 0:
        devnull = os.open(os.devnull, os.O_RDWR)
        os.dup2(devnull, 0)
        os.dup2(devnull, 1)
        os.dup2(devnull, 2)
        serve_on_socket(listener)
        os._exit(0)

    listener.close()
    proxy = f"http://127.0.0.1:{port}"
    env = os.environ.copy()
    for key in (
        "HTTP_PROXY",
        "HTTPS_PROXY",
        "ALL_PROXY",
        "http_proxy",
        "https_proxy",
        "all_proxy",
    ):
        env[key] = proxy
    env.pop("NO_PROXY", None)
    env.pop("no_proxy", None)
    os.execvpe("mcp-server-fetch", ["mcp-server-fetch"], env)


if __name__ == "__main__":
    main()
