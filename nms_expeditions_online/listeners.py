"""The loopback servers: one for the game over TLS, one for the revocation list."""

import socket
import socketserver
import ssl
import sys
import threading
from collections.abc import Collection
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

from nms_expeditions_online.console import log
from nms_expeditions_online.expedition import Expedition
from nms_expeditions_online.forwarding import InvalidRequestError, Request, Response, Upstream, UpstreamError
from nms_expeditions_online.interception import answer
from nms_expeditions_online.request_reader import BadRequestError, read_body
from nms_expeditions_online.sockets import Deadline, SocketRegistry, shut_down

LOOPBACK = "127.0.0.1"
MAX_CONNECTIONS = 32
CLIENT_TIMEOUT = 30.0
CRL_TIMEOUT = 5.0
# How long a refused client can finish its request, so that it can read the refusal.
DRAIN_TIMEOUT = 1.0


def claim_address(sock: socket.socket) -> None:
    """Prepare a listener so that no other program shares its port.

    On Windows SO_REUSEADDR lets two programs bind the same port. On Linux it only skips the wait after a stop.
    """
    exclusive = getattr(socket, "SO_EXCLUSIVEADDRUSE", None)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR if exclusive is None else exclusive, 1)


class LoopbackServer(ThreadingHTTPServer):
    """A server on 127.0.0.1 with a thread for each connection and a limit on the connections."""

    allow_reuse_address = False
    block_on_close = False
    daemon_threads = True
    request_queue_size = 128
    timeout = 0.1  # how fast serve() sees a stop

    def __init__(self, port: int, handler: type[BaseHTTPRequestHandler]) -> None:
        self.sockets = SocketRegistry()
        self.stopping = threading.Event()
        self.port = port  # with port 0 the bind sets the real one
        self._slots = threading.BoundedSemaphore(MAX_CONNECTIONS)
        super().__init__((LOOPBACK, port), handler)

    def server_bind(self) -> None:
        """Bind without the slow reverse lookup of HTTPServer."""
        claim_address(self.socket)
        socketserver.TCPServer.server_bind(self)
        self.port = int(self.server_address[1])

    def serve(self) -> None:
        """Accept connections until end_connections(). A failure of one connection does not end the loop."""
        while not self.stopping.is_set():
            try:
                self.handle_request()
            except (OSError, ValueError, RuntimeError) as error:
                if not self.stopping.wait(self.timeout):
                    log(f"[ERROR] {type(error).__name__}: {error}")

    def end_connections(self) -> None:
        """End serve() and all connections. The caller closes the listener after serve() returned."""
        self.stopping.set()
        self.sockets.close_all()

    def process_request(self, request: Any, client_address: Any) -> None:
        if not self._slots.acquire(blocking=False):
            log(f"[WARN] Max connections ({MAX_CONNECTIONS}) reached, rejecting {client_address}")
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, client_address)
        except BaseException:
            self._slots.release()
            raise

    def process_request_thread(self, request: Any, client_address: Any) -> None:
        self.sockets.add(request)
        try:
            super().process_request_thread(request, client_address)
        finally:
            self.sockets.discard(request)
            self._slots.release()

    def handle_error(self, request: Any, client_address: Any) -> None:
        """Write one line in place of a traceback."""
        error = sys.exc_info()[1]
        if not self.stopping.is_set() and not isinstance(error, OSError):
            log(f"[ERROR] {type(error).__name__}: {error}")


class NamedSocket(ssl.SSLSocket):
    """A TLS socket that knows which server name the client asked for."""

    server_name: str | None = None
    refused: bool = False


class GameServer(LoopbackServer):
    """The TLS server for the game."""

    def __init__(self, port: int, expedition: Expedition) -> None:
        super().__init__(port, GameHandler)
        self.expedition = expedition
        self.context: ssl.SSLContext | None = None
        self.upstream: Upstream | None = None

    def configure(self, context: ssl.SSLContext, upstream: Upstream) -> None:
        """Set what is known only after the bind. Call this before serve()."""
        accept_only(context, upstream.addresses.keys())
        self.context, self.upstream = context, upstream

    def finish_request(self, request: Any, client_address: Any) -> None:
        """Do the handshake in the thread of the connection, then serve its requests."""
        assert self.context is not None
        with self.context.wrap_socket(request, server_side=True, do_handshake_on_connect=False) as tls:
            self.sockets.add(tls)
            try:
                if self._shake_hands(tls, client_address):
                    super().finish_request(tls, client_address)
            finally:
                self.sockets.discard(tls)

    def _shake_hands(self, tls: ssl.SSLSocket, client_address: Any) -> bool:
        assert isinstance(tls, NamedSocket)
        try:
            tls.settimeout(CLIENT_TIMEOUT)
            tls.do_handshake()
        except OSError as error:
            if not self.stopping.is_set() and not tls.refused:
                log(f"[TLS ERROR] {error} (from {client_address})")
            return False
        return tls.server_name is not None


def accept_only(context: ssl.SSLContext, hostnames: Collection[str]) -> None:
    """Refuse a handshake with no server name or a name that is not in the list."""

    def check_name(tls: ssl.SSLSocket | ssl.SSLObject, name: str | None, _context: ssl.SSLContext) -> int | None:
        assert isinstance(tls, NamedSocket)
        if name is None or name.lower() not in hostnames:
            tls.refused = True
            log(f"[WARN] {'No server name' if name is None else f'Unknown hostname {name!r}'}, closing")
            return ssl.ALERT_DESCRIPTION_UNRECOGNIZED_NAME
        tls.server_name = name.lower()
        return None

    context.sslsocket_class = NamedSocket
    context.sni_callback = check_name


class GameHandler(BaseHTTPRequestHandler):
    """Reads each request of the game, gets its answer and sends it."""

    protocol_version = "HTTP/1.1"
    timeout = CLIENT_TIMEOUT
    server: GameServer
    connection: NamedSocket

    def _answer(self) -> None:
        """Answer one request. Each failure closes the connection."""
        host = self.connection.server_name
        upstream = self.server.upstream
        assert host is not None and upstream is not None
        try:
            request = self._read_request()
            log(f"{request.method} https://{host}{request.path}")
            self._send(answer(host, request, upstream, self.server.expedition))
        except BadRequestError as error:
            self._refuse(error.status, str(error))
        except InvalidRequestError:
            self._refuse(HTTPStatus.BAD_REQUEST, "the request line or a header is not valid")
        except UpstreamError as error:
            if not self.server.stopping.is_set():
                log(f"[ERROR] {host}: the real server failed ({error})")
            self.send_error(error.status)

    do_GET = do_HEAD = do_POST = do_PUT = do_PATCH = do_DELETE = do_OPTIONS = do_TRACE = _answer

    def _read_request(self) -> Request:
        if self.request_version == "HTTP/0.9":
            raise BadRequestError(HTTPStatus.BAD_REQUEST, "HTTP/0.9 is not supported")
        # The parser stops at a line that is not a header and treats the rest as a body.
        if self.headers.defects or self.headers.get_payload():
            raise BadRequestError(HTTPStatus.BAD_REQUEST, "a header line is not valid")
        body = read_body(self.headers, self.rfile, self._send_continue)
        return Request(
            method=self.command,
            target=self.requestline.split()[1],  # self.path loses a second slash at the start
            headers=tuple(self.headers.items()),
            body=body,
            chunked="Transfer-Encoding" in self.headers,
        )

    def handle_expect_100(self) -> bool:
        """Do not ask for the body yet. _send_continue() does it after the check of its length."""
        return True

    def _send_continue(self) -> None:
        if self.headers.get("Expect", "").lower() == "100-continue" and self.request_version != "HTTP/1.0":
            self.send_response_only(HTTPStatus.CONTINUE)
            self.end_headers()

    def _send(self, response: Response) -> None:
        close = self.close_connection
        self.send_response_only(response.status, response.reason)
        for name, value in response.headers:
            self.send_header(name, value)
        self.end_headers()
        self.wfile.write(response.body)
        # send_header() clears this for "Connection: keep-alive", but the game asked for a close.
        self.close_connection = self.close_connection or close

    def _refuse(self, status: HTTPStatus, reason: str) -> None:
        log(f"[WARN] Refused a request: {reason}")
        self.send_error(status)
        self._drain()

    def _drain(self) -> None:
        """Read what the client still sends. A close with unread data would delete the refusal on its way."""
        shut_down(self.connection, socket.SHUT_WR)
        with Deadline(DRAIN_TIMEOUT) as deadline:
            deadline.watch(self.connection)
            while not deadline.expired and self.rfile.read1(65536):
                pass

    def log_message(self, format: str, *args: Any) -> None:
        """Write nothing. The messages of the base class contain the query string."""


class RevocationServer(LoopbackServer):
    """Serves the revocation list over plain HTTP, as Windows expects it."""

    def __init__(self, port: int) -> None:
        super().__init__(port, RevocationHandler)
        self.revocation_list = b""


class RevocationHandler(BaseHTTPRequestHandler):
    """Answers each GET with the revocation list."""

    timeout = CRL_TIMEOUT
    server: RevocationServer

    def do_GET(self) -> None:
        body = self.server.revocation_list
        self.send_response(HTTPStatus.OK)
        self.send_header("Content-Type", "application/pkix-crl")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format: str, *args: Any) -> None:
        """Write nothing."""
