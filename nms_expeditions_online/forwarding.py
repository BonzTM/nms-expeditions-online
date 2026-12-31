"""Send a request to the real server and frame its answer for the game."""

import http.client
import socket
import ssl
from collections.abc import Mapping
from dataclasses import dataclass, replace

from nms_expeditions_online.sockets import Deadline, SocketRegistry

MAX_BODY_SIZE = 10 * 1024 * 1024
IO_TIMEOUT = 15.0
TOTAL_TIMEOUT = 120.0

Headers = tuple[tuple[str, str], ...]


@dataclass(frozen=True)
class Request:
    """A request of the game. The body has no chunk framing."""

    method: str
    target: str
    headers: Headers
    body: bytes | None
    chunked: bool

    @property
    def path(self) -> str:
        """The target without the query string."""
        return self.target.split("?", 1)[0]


@dataclass(frozen=True)
class Response:
    """An answer. The body has no chunk framing but keeps its content encoding."""

    status: int
    reason: str
    headers: Headers
    body: bytes


class InvalidRequestError(Exception):
    """The request cannot be sent as it is."""


class UpstreamError(Exception):
    """The real server gave no usable answer."""

    status = 502


class UpstreamTimeoutError(UpstreamError):
    """The real server did not answer in time."""

    status = 504


class _Connection(http.client.HTTPConnection):
    """One verified TLS connection to a fixed address."""

    def __init__(self, upstream: "Upstream", host: str, deadline: Deadline) -> None:
        super().__init__(host)
        self._upstream = upstream
        self._deadline = deadline
        self._tls: ssl.SSLSocket | None = None

    def connect(self) -> None:
        """Connect and check the certificate. Nothing of the request is sent before that."""
        upstream, deadline = self._upstream, self._deadline
        address = (upstream.addresses[self.host], upstream.port)
        raw = socket.create_connection(address, timeout=deadline.limit(upstream.io_timeout))
        try:
            tls = upstream.context.wrap_socket(raw, server_hostname=self.host, do_handshake_on_connect=False)
        except BaseException:
            raw.close()
            raise
        self.sock = self._tls = tls
        tls.settimeout(deadline.limit(upstream.io_timeout))
        upstream.sockets.add(tls)
        deadline.watch(tls)
        tls.do_handshake()

    def end(self) -> None:
        """Close the connection. close() alone can run while the answer is still being read."""
        self.close()
        if self._tls is not None:
            self._upstream.sockets.discard(self._tls)

    def _encode_request(self, request: str) -> bytes:
        # The standard library allows only ASCII. The handler decoded the bytes of the game as Latin-1.
        return request.encode("latin-1")


def _write_head(connection: _Connection, request: Request) -> None:
    """Queue the request line and the headers without a change. This does not connect."""
    try:
        connection.putrequest(request.method, request.target, skip_host=True, skip_accept_encoding=True)
        for name, value in request.headers:
            connection.putheader(name, value)
    except (ValueError, http.client.HTTPException) as error:
        raise InvalidRequestError from error


def _read_response(connection: _Connection) -> Response:
    with connection.getresponse() as raw:
        body = raw.read(MAX_BODY_SIZE + 1)
        if len(body) > MAX_BODY_SIZE:
            raise UpstreamError("the answer is larger than 10 MiB")
        if raw.length:
            raise UpstreamError("the answer is incomplete")
        return Response(raw.status, raw.reason, tuple(raw.getheaders()), body)


class Upstream:
    """The real servers. Each request uses its own connection, as the game would after a pause."""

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
            connection = _Connection(self, host, deadline)
            _write_head(connection, request)
            try:
                connection.endheaders(request.body, encode_chunked=request.chunked)
                response = _read_response(connection)
                if deadline.expired:  # an answer without a length ends like a complete one
                    raise TimeoutError
                return response
            except (OSError, http.client.HTTPException, UpstreamError) as error:
                raise _describe(error, deadline.expired) from error
            finally:
                connection.end()

    def check(self, host: str, total_timeout: float) -> str | None:
        """Connect and check the certificate without a request. Return the problem or None."""
        with Deadline(total_timeout) as deadline:
            connection = _Connection(self, host, deadline)
            try:
                connection.connect()
            except OSError as error:
                return str(_describe(error, deadline.expired))
            finally:
                connection.end()
        return None


def _describe(error: Exception, expired: bool) -> UpstreamError:
    if expired or isinstance(error, TimeoutError):
        return UpstreamTimeoutError("no answer in time")
    if isinstance(error, UpstreamError):
        return error
    return UpstreamError(f"{type(error).__name__}: {error}")


def _without(headers: Headers, *names: str) -> Headers:
    return tuple((name, value) for name, value in headers if name.lower() not in names)


def _with_length(response: Response, *dropped: str) -> Response:
    headers = _without(response.headers, "transfer-encoding", "content-length", *dropped)
    return replace(response, headers=(*headers, ("Content-Length", str(len(response.body)))))


def frame(method: str, response: Response) -> Response:
    """Give the answer a length when it has none. All other headers stay as they are."""
    if method == "HEAD" or response.status in (204, 304):
        return replace(response, body=b"")
    names = {name.lower() for name, _ in response.headers}
    if "transfer-encoding" in names or "content-length" not in names:
        return _with_length(response)
    return response


def with_json_body(method: str, response: Response, body: bytes) -> Response:
    """Replace the body with plain JSON and the status with 200. The other headers stay."""
    result = _with_length(replace(response, status=200, reason="OK", body=body), "content-encoding")
    if not any(name.lower() == "content-type" for name, _ in result.headers):
        result = replace(result, headers=(("Content-Type", "application/json; charset=utf-8"), *result.headers))
    return replace(result, body=b"") if method == "HEAD" else result
