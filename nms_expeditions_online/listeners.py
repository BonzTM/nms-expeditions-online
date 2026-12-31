"""The loopback servers: one for the game over TLS, one for the revocation list."""

import socket
import socketserver
import ssl
import sys
import threading
from collections.abc import Collection
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler
from typing import Any

from nms_expeditions_online.console import log
from nms_expeditions_online.expedition import Expedition
from nms_expeditions_online.forwarding import Response, Upstream, UpstreamError, frame
from nms_expeditions_online.http_head import field
from nms_expeditions_online.interception import answer
from nms_expeditions_online.request_reader import BadRequestError, read_request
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


class LoopbackServer(socketserver.ThreadingTCPServer):
    """A server on 127.0.0.1 with a thread for each connection and a limit on the connections."""

    allow_reuse_address = False
    block_on_close = False
    daemon_threads = True
    request_queue_size = 128
    timeout = 0.1  # how fast serve() sees a stop

    def __init__(self, port: int, handler: type[socketserver.BaseRequestHandler]) -> None:
        self.sockets = SocketRegistry()
        self.stopping = threading.Event()
        self.port = port  # with port 0 the bind sets the real one
        self._slots = threading.BoundedSemaphore(MAX_CONNECTIONS)
        super().__init__((LOOPBACK, port), handler)

    def server_bind(self) -> None:
        claim_address(self.socket)
        super().server_bind()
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


class GameHandler(socketserver.StreamRequestHandler):
    """Reads each request of the game, gets its answer and sends it."""

    timeout = CLIENT_TIMEOUT
    disable_nagle_algorithm = True
    server: GameServer
    connection: NamedSocket

    def handle(self) -> None:
        """Serve requests until the game or a failure closes the connection."""
        while self._serve_request():
            pass

    def _serve_request(self) -> bool:
        """Answer one request. Return whether the connection stays open."""
        host = self.connection.server_name
        upstream = self.server.upstream
        assert host is not None and upstream is not None
        try:
            received = read_request(self.rfile, self._send_continue)
            if received is None:
                return False
            request, close = received
            log(f"{request.method} https://{host}{request.path}")
            # One write, because the network stack delays a second small one.
            self.wfile.write(answer(host, request, upstream, self.server.expedition).to_bytes())
            return not close
        except BadRequestError as error:
            log(f"[WARN] Refused a request: {error}")
            self.wfile.write(_failure(error.status).to_bytes())
            self._drain()
        except UpstreamError as error:
            if not self.server.stopping.is_set():
                log(f"[ERROR] {host}: the real server failed ({error})")
            self.wfile.write(frame(request.method, _failure(HTTPStatus(error.status))).to_bytes())
        return False

    def _send_continue(self) -> None:
        self.wfile.write(b"HTTP/1.1 100 Continue\r\n\r\n")

    def _drain(self) -> None:
        """Read what the client still sends. A close with unread data would delete the refusal on its way."""
        shut_down(self.connection, socket.SHUT_WR)
        with Deadline(DRAIN_TIMEOUT) as deadline:
            deadline.watch(self.connection)
            while not deadline.expired and self.rfile.read1(65536):
                pass


def _failure(status: HTTPStatus) -> Response:
    """Build the answer of the proxy itself."""
    body = f"{status.value} {status.phrase}\n".encode()
    headers = (
        field("Content-Type", "text/plain; charset=utf-8"),
        field("Content-Length", str(len(body))),
        field("Connection", "close"),
    )
    return Response(status.value, status.phrase, headers, body)


class RevocationServer(LoopbackServer):
    """Serves the revocation list over plain HTTP, as Windows expects it."""

    def __init__(self, port: int) -> None:
        super().__init__(port, RevocationHandler)
        self.path = ""
        self.revocation_list = b""


class RevocationHandler(BaseHTTPRequestHandler):
    """Answers a GET for the address of this run with the revocation list."""

    timeout = CRL_TIMEOUT
    wbufsize = -1  # one write for the whole answer
    server: RevocationServer

    def do_GET(self) -> None:
        if self.path != self.server.path:
            self.send_error(HTTPStatus.NOT_FOUND)
            return
        body = self.server.revocation_list
        self.send_response(HTTPStatus.OK)
        self.send_header("Content-Type", "application/pkix-crl")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format: str, *args: Any) -> None:
        """Write nothing."""
