"""One run of the proxy: it owns the listeners, the certificates, the addresses and the connections."""

import errno
import ssl
import threading
import time
from collections.abc import Callable, Mapping
from typing import TypeVar

from nms_expeditions_online.certificates import Authority, create_session_certificates
from nms_expeditions_online.console import log, say
from nms_expeditions_online.dns_resolve import ResolveError, resolve_all
from nms_expeditions_online.expedition import Expedition
from nms_expeditions_online.forwarding import IO_TIMEOUT, Upstream
from nms_expeditions_online.game_hosts import NMS_HOSTNAMES
from nms_expeditions_online.listeners import LOOPBACK, GameServer, LoopbackServer, RevocationServer
from nms_expeditions_online.platform_utils import is_windows
from nms_expeditions_online.trust_store import TrustStore, system_trust_store

PORT = 443
CRL_PORT = 18625
WSAEACCES = 10013
UPSTREAM_CHECK_TIMEOUT = 5.0
BIND_INTERVAL = 0.25

Server = TypeVar("Server", bound=LoopbackServer)


class StartError(Exception):
    """The proxy did not start. The text is for the user."""


def bind_problem(error: OSError, port: int) -> str:
    """Explain why the bind failed. Windows reports an exclusive port as "access denied"."""
    if error.errno == errno.EADDRINUSE or getattr(error, "winerror", None) == WSAEACCES:
        return (
            f"Port {port} is already in use.\n"
            f"Close any web servers, VPNs, or other software using port {port} and try again."
        )
    return f"Cannot listen on port {port}: {error}"


class ProxyServer:
    """Starts once and stops once. Create a new object for the next run.

    stop() is safe in each state, from each thread and more than once. The parameters after the expedition exist
    for the tests. They are not settings, because the program runs with administrator rights.
    """

    def __init__(
        self,
        expedition: Expedition,
        *,
        port: int = PORT,
        crl_port: int | None = None,
        resolve: Callable[[], Mapping[str, str]] = resolve_all,
        upstream_port: int = PORT,
        upstream_context: ssl.SSLContext | None = None,
        upstream_timeout: float = IO_TIMEOUT,
        trust_store: TrustStore | None = None,
    ) -> None:
        self.expedition = expedition
        self.authority: Authority | None = None
        self.port = port
        self._crl_port = CRL_PORT if crl_port is None and is_windows() else crl_port
        self._resolve = resolve
        self._upstream_port = upstream_port
        self._upstream_context = upstream_context
        self._upstream_timeout = upstream_timeout
        self._trust_store = trust_store or system_trust_store()
        self._upstream: Upstream | None = None
        self._servers: list[LoopbackServer] = []
        self._threads: list[threading.Thread] = []
        self._stopping = threading.Event()
        self._trust_lock = threading.Lock()
        self._is_trusted = False
        self._bind_deadline = 0.0
        self._waits_for_port = False

    def start(self, *, bind_timeout: float = 0.0) -> None:
        """Start the proxy, or raise StartError and leave nothing behind.

        The certificate becomes trusted last, when nothing else can fail any more. bind_timeout is how long to wait
        for a busy port.
        """
        self._bind_deadline = time.monotonic() + bind_timeout
        self._waits_for_port = bind_timeout > 0
        try:
            self._start()
        except (OSError, RuntimeError) as error:  # for example a full disk, an antivirus, or no more threads
            self.stop()
            raise StartError(f"The proxy did not start: {type(error).__name__}: {error}") from error
        except BaseException:
            self.stop()
            raise

    def stop(self) -> str | None:
        """Remove the certificate, then close the ports and connections. Return the problem of the removal."""
        self._stopping.set()
        try:
            return self._distrust()
        finally:
            for server in self._servers:
                server.end_connections()
            for thread in self._threads:
                if thread.is_alive():
                    thread.join(timeout=2)
            for server in self._servers:
                server.server_close()

    def check_upstream(self) -> str | None:
        """Connect to each real server without a request. Return the first problem or None."""
        assert self._upstream is not None
        for hostname in NMS_HOSTNAMES:
            problem = self._upstream.check(hostname, UPSTREAM_CHECK_TIMEOUT)
            if problem:
                return f"{hostname}: {problem}"
        return None

    def _start(self) -> None:
        game, revocation = self._open_listeners()
        say(f"Loaded expedition: SeasonId={self.expedition.season_id}")
        self._remove_stale_authority()
        context_to_upstream = self._upstream_context or ssl.create_default_context()
        addresses = self._resolve_addresses()
        crl_port = CRL_PORT if revocation is None else revocation.port
        self.authority, context = create_session_certificates(NMS_HOSTNAMES, f"http://{LOOPBACK}:{crl_port}")
        self._upstream = Upstream(
            addresses, self._upstream_port, context_to_upstream, game.sockets, self._upstream_timeout
        )
        game.configure(context, self._upstream)
        if revocation is not None:
            revocation.path = self.authority.crl_path
            revocation.revocation_list = self.authority.revocation_list
        self._serve()
        self._trust(self.authority)

    def _open_listeners(self) -> tuple[GameServer, RevocationServer | None]:
        """Bind the ports first. This is quick, and it shows that no other copy of this program runs."""
        game = self._bind(self.port, lambda: GameServer(self.port, self.expedition))
        self.port = game.port
        crl_port = self._crl_port
        return game, None if crl_port is None else self._bind(crl_port, lambda: RevocationServer(crl_port))

    def _bind(self, port: int, create: Callable[[], Server]) -> Server:
        """Create a listener. Try again until the deadline while the port is busy.

        Windows keeps an exclusive port busy while a connection of the run before is still open.
        """
        while True:
            try:
                server = create()
            except OSError as error:
                if time.monotonic() < self._bind_deadline and not self._stopping.wait(BIND_INTERVAL):
                    continue
                hint = "\nIf No Man's Sky is running, close the game first." if self._waits_for_port else ""
                raise StartError(bind_problem(error, port) + hint) from error
            self._servers.append(server)
            return server

    def _resolve_addresses(self) -> Mapping[str, str]:
        say("Resolving NMS server IPs...")
        try:
            addresses = self._resolve()
        except ResolveError as error:
            raise StartError(str(error)) from error
        for hostname, address in addresses.items():
            log(f"{hostname} -> {address}")
        return addresses

    def _serve(self) -> None:
        for server in self._servers:
            thread = threading.Thread(target=server.serve, daemon=True)
            self._threads.append(thread)
            thread.start()

    def _remove_stale_authority(self) -> None:
        """Remove what a crash left. This program is the only copy, because it owns the port."""
        with self._trust_lock:
            problem = self._trust_store.remove()
        if problem:
            say(f"WARNING: {problem}")

    def _trust(self, authority: Authority) -> None:
        """Make the system trust the certificate. A stop that came first wins."""
        with self._trust_lock:
            if self._stopping.is_set():
                raise StartError("The proxy was stopped during the start.")
            self._is_trusted = True  # before the call, because an interrupted call can still succeed
            problem = self._trust_store.install(authority.certificate)
        if problem:
            say(f"WARNING: Failed to install the proxy CA certificate: {problem}")
            say("  The game may not trust the proxy's TLS certificates.")

    def _distrust(self) -> str | None:
        with self._trust_lock:
            if not self._is_trusted:
                return None
            problem = self._trust_store.remove()
            self._is_trusted = problem is not None
            return problem
