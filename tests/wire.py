"""A raw client that plays the game."""

import http.client
import socket


class GameClient:
    """One TLS connection to the proxy. It sends exact bytes and reads one answer at a time."""

    def __init__(self, proxy, hostname, context=None, timeout=8):
        raw = socket.create_connection(("127.0.0.1", proxy.port), timeout=timeout)
        self.tls = (context or proxy.client_context()).wrap_socket(raw, server_hostname=hostname)
        self._stream = self.tls.makefile("rb")

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self._stream.close()
        self.tls.close()

    def send(self, data):
        self.tls.sendall(data)

    def receive(self, method="GET"):
        """Read one answer. Return the status, the header list and the body."""
        response = http.client.HTTPResponse(_Shared(self._stream), method=method)
        response.begin()
        return response.status, response.getheaders(), response.read()

    def ask(self, data, method="GET"):
        self.send(data)
        return self.receive(method)

    def read_to_end(self):
        return self._stream.read()


class _Shared:
    """Gives HTTPResponse a buffer that stays open, so that the next answer is not lost."""

    def __init__(self, stream):
        self._stream = stream

    def makefile(self, _mode):
        return self

    def __getattr__(self, name):
        return getattr(self._stream, name)

    def close(self):
        pass


def request(method, target, host, *headers, body=b""):
    lines = [f"{method} {target} HTTP/1.1", f"Host: {host}", *headers]
    return "\r\n".join(lines).encode("latin-1") + b"\r\n\r\n" + body


def header(headers, name):
    """Return all values of a header."""
    return [value for key, value in headers if key.lower() == name.lower()]


def chunked(*chunks, headers=()):
    """Build an answer with chunk framing."""
    head = "\r\n".join(["HTTP/1.1 200 OK", *headers, "Transfer-Encoding: chunked"]).encode()
    return head + b"\r\n\r\n" + b"".join(b"%x\r\n%s\r\n" % (len(c), c) for c in chunks) + b"0\r\n\r\n"


def ask(proxy, host, data, method="GET"):
    """Send one request on a new connection."""
    with GameClient(proxy, host) as client:
        return client.ask(data, method)


def problem_lines(capsys):
    """Return the console lines that report a problem."""
    return [line for line in capsys.readouterr().out.splitlines() if "[ERROR]" in line or "[WARN]" in line]
