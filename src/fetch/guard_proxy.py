"""In-container egress guard for the fetch MCP sandbox.

The fetch server is expected to point HTTP_PROXY/HTTPS_PROXY at this local
proxy. Every destination is resolved once and rejected unless all addresses are
public, which blocks loopback, private, link-local, and cloud-metadata targets
(including DNS-rebinding style private answers). The proxy connects to the
validated address directly instead of resolving the host a second time.
"""

import ipaddress
import select
import socket
import threading
import urllib.parse

ALLOWED_PORTS = {80, 443}
MAX_HEADER_BYTES = 64 * 1024
MAX_REQUEST_BODY = 1024 * 1024


def is_public_ip(addr):
    try:
        ip = ipaddress.ip_address(str(addr).split("%", 1)[0])
    except ValueError:
        return False
    if isinstance(ip, ipaddress.IPv6Address) and ip.ipv4_mapped is not None:
        ip = ip.ipv4_mapped
    if (
        ip.is_multicast
        or ip.is_private
        or ip.is_loopback
        or ip.is_link_local
        or ip.is_reserved
        or ip.is_unspecified
    ):
        return False
    return ip.is_global


def parse_authority(authority, default_port):
    authority = authority.strip()
    if not authority:
        raise PermissionError("empty host")
    if authority.startswith("["):
        end = authority.find("]")
        if end == -1:
            raise PermissionError("invalid IPv6 host")
        host = authority[1:end]
        rest = authority[end + 1 :]
        port = default_port
        if rest.startswith(":"):
            port_text = rest[1:]
            if not port_text.isdigit():
                raise PermissionError("invalid port")
            port = int(port_text)
        elif rest:
            raise PermissionError("invalid host")
    else:
        if authority.count(":") > 1:
            raise PermissionError("invalid host")
        if ":" in authority:
            host, port_text = authority.rsplit(":", 1)
            if not port_text.isdigit():
                raise PermissionError("invalid port")
            port = int(port_text)
        else:
            host = authority
            port = default_port
    if not host or not (0 < port < 65536):
        raise PermissionError("invalid host or port")
    return host, port


def resolve_public(host, port):
    try:
        infos = socket.getaddrinfo(host, port, type=socket.SOCK_STREAM)
    except (socket.gaierror, UnicodeError, OSError) as exc:
        raise PermissionError(f"cannot resolve host: {host}") from exc
    resolved = []
    for family, socktype, proto, _canonname, sockaddr in infos:
        if not is_public_ip(sockaddr[0]):
            raise PermissionError(f"blocked non-public address for {host}")
        resolved.append((family, socktype, proto, sockaddr))
    if not resolved:
        raise PermissionError(f"cannot resolve host: {host}")
    return resolved


def connect_public(host, port):
    if port not in ALLOWED_PORTS:
        raise PermissionError(f"blocked port: {port}")
    last_error = None
    for family, socktype, proto, sockaddr in resolve_public(host, port):
        sock = socket.socket(family, socktype, proto)
        sock.settimeout(10)
        try:
            sock.connect(sockaddr)
            sock.settimeout(None)
            return sock
        except OSError as exc:
            last_error = exc
            sock.close()
    raise PermissionError("connection failed") from last_error


def _read_headers(client):
    chunks = []
    total = 0
    while True:
        chunk = client.recv(4096)
        if not chunk:
            break
        chunks.append(chunk)
        total += len(chunk)
        if total > MAX_HEADER_BYTES:
            raise PermissionError("request headers too large")
        data = b"".join(chunks)
        if b"\r\n\r\n" in data:
            return data
    return b"".join(chunks)


def _relay(left, right):
    sockets = [left, right]
    while True:
        try:
            readable, _, _ = select.select(sockets, [], [], 60)
        except OSError:
            return
        if not readable:
            return
        for sock in readable:
            try:
                data = sock.recv(65536)
            except OSError:
                return
            if not data:
                return
            other = right if sock is left else left
            try:
                other.sendall(data)
            except OSError:
                return


class ProxyConnection:
    def __init__(self, client):
        self.client = client

    def _deny(self, reason):
        body = f"Blocked by mcp-box fetch guard: {reason}\n".encode("utf-8")
        response = (
            b"HTTP/1.1 403 Forbidden\r\n"
            b"Content-Type: text/plain; charset=utf-8\r\n"
            b"Content-Length: "
            + str(len(body)).encode("ascii")
            + b"\r\nConnection: close\r\n\r\n"
            + body
        )
        try:
            self.client.sendall(response)
        except OSError:
            pass

    def handle(self):
        client = self.client
        client.settimeout(15)
        upstream = None
        try:
            data = _read_headers(client)
            if not data:
                return
            head, _, rest = data.partition(b"\r\n\r\n")
            lines = head.decode("iso-8859-1").split("\r\n")
            parts = lines[0].split()
            if len(parts) < 3:
                raise PermissionError("malformed request")
            method, target, version = parts[0].upper(), parts[1], parts[2]
            headers = lines[1:]

            if method == "CONNECT":
                host, port = parse_authority(target, 443)
                upstream = connect_public(host, port)
                client.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
                if rest:
                    upstream.sendall(rest)
                _relay(client, upstream)
                return

            if method not in ("GET", "HEAD"):
                raise PermissionError("only GET and HEAD are allowed")
            if not target.lower().startswith("http://"):
                raise PermissionError("absolute http:// URL required")
            parsed = urllib.parse.urlsplit(target)
            if parsed.scheme.lower() != "http" or not parsed.hostname:
                raise PermissionError("invalid URL")
            port = parsed.port or 80
            upstream = connect_public(parsed.hostname, port)
            path = urllib.parse.urlunsplit(("", "", parsed.path or "/", parsed.query, ""))
            forwarded = []
            has_host = False
            for header in headers:
                name = header.split(":", 1)[0].strip().lower()
                if name in ("proxy-connection", "proxy-authorization", "connection"):
                    continue
                if name == "host":
                    has_host = True
                forwarded.append(header)
            if not has_host:
                forwarded.insert(0, f"Host: {parsed.hostname}")
            request = (
                f"{method} {path} {version}\r\n"
                + "\r\n".join(forwarded)
                + "\r\n\r\n"
            )
            upstream.sendall(request.encode("iso-8859-1"))
            if rest:
                if len(rest) > MAX_REQUEST_BODY:
                    raise PermissionError("request body too large")
                upstream.sendall(rest)
            _relay(client, upstream)
        except PermissionError as exc:
            self._deny(str(exc))
        except OSError:
            pass
        finally:
            if upstream is not None:
                try:
                    upstream.close()
                except OSError:
                    pass


def _serve_connection(client):
    try:
        ProxyConnection(client).handle()
    finally:
        try:
            client.close()
        except OSError:
            pass


def serve_on_socket(listener):
    while True:
        try:
            client, _addr = listener.accept()
        except OSError:
            return
        threading.Thread(target=_serve_connection, args=(client,), daemon=True).start()
