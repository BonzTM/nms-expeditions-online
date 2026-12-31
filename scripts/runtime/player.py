"""The game's side of a connection. Runs as an ordinary user.

Reads one conversation as JSON from standard input and writes what it saw as JSON.
Bytes travel as Latin-1 text. The names go through the hosts file, as in the game.
"""

import http.client
import io
import json
import socket
import ssl
import sys
import time


class _SharedReader(io.BufferedReader):
    """Lets several responses of one connection use the same buffer."""

    def __init__(self, tls: ssl.SSLSocket) -> None:
        super().__init__(socket.SocketIO(tls, "rb"))

    def makefile(self, _mode: str) -> "_SharedReader":
        return self

    def close(self) -> None:
        """Stay open after a response, for the next one."""


def _response(reader: _SharedReader, method: str) -> dict:
    response = http.client.HTTPResponse(reader, method=method)  # type: ignore[arg-type]
    response.begin()
    body = response.read()
    return {"status": response.status, "headers": response.getheaders(), "body": body.decode("latin-1")}


def _until_quiet(tls: ssl.SSLSocket, seconds: float) -> dict:
    data, ended = b"", False
    tls.settimeout(seconds)
    try:
        while part := tls.recv(65536):
            data += part
        ended = True
    except TimeoutError:
        pass
    return {"data": data.decode("latin-1"), "ended": ended}


def _connect(talk: dict, result: dict) -> ssl.SSLSocket:
    context = ssl._create_unverified_context()  # The game under Proton does not check it either.
    if talk.get("alpn"):
        context.set_alpn_protocols(talk["alpn"])
    raw = socket.create_connection((talk["host"], 443), 5)
    result["address"] = raw.getpeername()[0]
    raw.settimeout(talk.get("timeout", 10))
    name = talk["host"] if talk.get("sni") is None else talk["sni"] or None
    return context.wrap_socket(raw, server_hostname=name)


def _perform(talk: dict, result: dict) -> None:
    with _connect(talk, result) as tls:
        result["alpn"] = tls.selected_alpn_protocol()
        reader = _SharedReader(tls)
        for step in talk["steps"]:
            if "send" in step:
                tls.sendall(step["send"].encode("latin-1") * step.get("times", 1))
            elif "response" in step:
                result["steps"].append(_response(reader, step["response"]))
            elif "read" in step:
                result["steps"].append(_until_quiet(tls, step["read"]))


def main() -> None:
    talk = json.load(sys.stdin)
    result: dict = {"steps": [], "error": None}
    start = time.monotonic()
    try:
        _perform(talk, result)
    except (OSError, ValueError, http.client.HTTPException) as error:
        result["error"] = f"{type(error).__name__}: {error}"
    result["seconds"] = round(time.monotonic() - start, 2)
    json.dump(result, sys.stdout)


if __name__ == "__main__":
    main()
