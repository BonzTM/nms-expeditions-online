"""Send a request to the real server and frame its answer for the game."""

import http.client
import io
import re
import socket
import ssl
from collections.abc import Mapping
from dataclasses import dataclass, replace
from typing import Any

from nms_expeditions_online.http_head import (
    HeadError,
    Headers,
    field,
    join_head,
    parse_answer_headers,
    read_head,
    values,
    without,
)
from nms_expeditions_online.sockets import Deadline, SocketRegistry

MAX_BODY_SIZE = 10 * 1024 * 1024
IO_TIMEOUT = 15.0
TOTAL_TIMEOUT = 120.0
MAX_INFORMATIONAL = 8
SWITCHING_PROTOCOLS = 101

_STATUS_LINE = re.compile(rb"HTTP/1\.[0-9] +([1-9][0-9]{2})(?: ([^\r]*))?")
# What http.client needs to find the end of the body.
_FRAMING = ("connection", "keep-alive", "transfer-encoding", "content-length")


@dataclass(frozen=True)
class Request:
    """A request of the game. The lines are the original ones. The body has no chunk framing."""

    method: str
    target: str
    first_line: bytes
    headers: Headers
    body: bytes
    chunked: bool

    @property
    def path(self) -> str:
        """The target without the query string."""
        return self.target.split("?", 1)[0]

    def to_bytes(self) -> bytes:
        """Return the bytes for the real server. A chunked body becomes one chunk."""
        body = self.body
        if self.chunked:
            body = (b"%X\r\n%s\r\n" % (len(body), body) if body else b"") + b"0\r\n\r\n"
        return join_head(self.first_line, self.headers) + body


@dataclass(frozen=True)
class Response:
    """An answer. The body has no chunk framing but keeps its content encoding."""

    status: int
    reason: str
    headers: Headers
    body: bytes

    def to_bytes(self) -> bytes:
        return join_head(f"HTTP/1.1 {self.status} {self.reason}".encode("latin-1"), self.headers) + self.body


class UpstreamError(Exception):
    """The real server gave no usable answer."""

    status = 502


class UpstreamTimeoutError(UpstreamError):
    """The real server did not answer in time."""

    status = 504


class _Answer(http.client.HTTPResponse):
    """Reads the head without the e-mail parser. The standard library then only reads the body."""

    raw_headers: Headers = ()

    def begin(self, **options: Any) -> None:
        stream = self.fp
        first_line, self.raw_headers = _read_final_head(stream)
        framing = [field(h.name, h.value) for h in self.raw_headers if h.name in _FRAMING]
        self.fp = io.BufferedReader(io.BytesIO(join_head(first_line, framing)))
        try:
            super().begin(**options)
        finally:
            self.fp = stream


def _read_final_head(stream: io.BufferedIOBase) -> tuple[bytes, Headers]:
    """Skip informational answers and return the head of the final one."""
    for _ in range(MAX_INFORMATIONAL + 1):
        lines = read_head(stream)
        if lines is None:
            raise UpstreamError("the server closed the connection without an answer")
        match = _STATUS_LINE.fullmatch(lines[0]) if lines else None
        if match is None:
            raise UpstreamError("the answer is not HTTP/1")
        status = int(match[1])
        if status == SWITCHING_PROTOCOLS:
            raise UpstreamError("the server changed the protocol")
        if status >= 200:
            return lines[0], parse_answer_headers(lines[1:])
    raise UpstreamError(f"more than {MAX_INFORMATIONAL} informational answers")


def _read_response(tls: ssl.SSLSocket, method: str) -> Response:
    with _Answer(tls, method=method) as answer:
        answer.begin()
        codings = values(answer.raw_headers, "transfer-encoding")
        # "identity" is obsolete and means no coding. 1.1.2 accepted it.
        if [coding.lower() for coding in codings] not in ([], ["chunked"], ["identity"]):
            raise UpstreamError("the transfer coding is not supported")
        body = answer.read(MAX_BODY_SIZE + 1)
        if len(body) > MAX_BODY_SIZE:
            raise UpstreamError("the answer is larger than 10 MiB")
        if answer.length:
            raise UpstreamError("the answer is incomplete")
        return Response(answer.status, answer.reason, answer.raw_headers, body)


class Upstream:
    """The real servers. Each request uses its own connection."""

    def __init__(
        self,
        addresses: Mapping[str, str],
        port: int,
        context: ssl.SSLContext,
        sockets: SocketRegistry,
        io_timeout: float = IO_TIMEOUT,
    ) -> None:
        self.addresses = addresses
        self.port = port
        self.context = context
        self.sockets = sockets
        self.io_timeout = io_timeout

    def send(self, host: str, request: Request, total_timeout: float = TOTAL_TIMEOUT) -> Response:
        """Send the request and read the answer within the total timeout."""
        with Deadline(total_timeout) as deadline:
            try:
                with self._open(host, deadline) as tls:
                    try:
                        self._shake_hands(tls, deadline)
                        tls.sendall(request.to_bytes())
                        response = _read_response(tls, request.method)
                    finally:
                        self.sockets.discard(tls)
                if deadline.expired:  # an answer without a length ends like a complete one
                    raise TimeoutError
                return response
            except (OSError, http.client.HTTPException, HeadError, UpstreamError) as error:
                raise _describe(error, deadline.expired) from error

    def check(self, host: str, total_timeout: float) -> str | None:
        """Connect and check the certificate without a request. Return the problem or None."""
        with Deadline(total_timeout) as deadline:
            try:
                with self._open(host, deadline) as tls:
                    try:
                        self._shake_hands(tls, deadline)
                    finally:
                        self.sockets.discard(tls)
            except OSError as error:
                return str(_describe(error, deadline.expired))
        return None

    def _open(self, host: str, deadline: Deadline) -> ssl.SSLSocket:
        """Connect to the fixed address of the host. The caller closes the socket."""
        raw = socket.create_connection((self.addresses[host], self.port), timeout=deadline.limit(self.io_timeout))
        try:
            raw.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            return self.context.wrap_socket(raw, server_hostname=host, do_handshake_on_connect=False)
        except BaseException:
            raw.close()
            raise

    def _shake_hands(self, tls: ssl.SSLSocket, deadline: Deadline) -> None:
        """Check the certificate. Nothing of the request is sent before that."""
        self.sockets.add(tls)
        deadline.watch(tls)
        tls.settimeout(deadline.limit(self.io_timeout))
        tls.do_handshake()


def _describe(error: Exception, expired: bool) -> UpstreamError:
    if expired or isinstance(error, TimeoutError):
        return UpstreamTimeoutError("no answer in time")
    if isinstance(error, UpstreamError):
        return error
    return UpstreamError(f"{type(error).__name__}: {error}")


def _with_length(response: Response, *dropped: str) -> Response:
    headers = without(response.headers, "transfer-encoding", "content-length", *dropped)
    return replace(response, headers=(*headers, field("Content-Length", str(len(response.body)))))


def frame(method: str, response: Response) -> Response:
    """Give the answer a length when it has none. All other headers stay as they are."""
    if method == "HEAD" or response.status in (204, 304):
        return replace(response, body=b"")
    has_length = values(response.headers, "content-length") == [str(len(response.body))]
    if values(response.headers, "transfer-encoding") or not has_length:
        return _with_length(response)
    return response


def with_json_body(method: str, response: Response, body: bytes) -> Response:
    """Replace the body with plain JSON and the status with 200. The other headers stay."""
    result = _with_length(replace(response, status=200, reason="OK", body=body), "content-encoding")
    if not values(result.headers, "content-type"):
        result = replace(result, headers=(field("Content-Type", "application/json; charset=utf-8"), *result.headers))
    return replace(result, body=b"") if method == "HEAD" else result
