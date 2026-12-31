"""Sockets that another thread can end."""

import socket
import threading
import time
from types import TracebackType


def shut_down(sock: socket.socket, how: int = socket.SHUT_RDWR) -> None:
    """End the traffic of a socket, so that a thread that waits on it continues.

    The plain socket method is used on purpose. SSLSocket.shutdown() removes the TLS state while the owner reads.
    """
    try:
        socket.socket.shutdown(sock, how)
    except OSError:
        pass  # it is already closed


class SocketRegistry:
    """The open sockets of a server. After close_all() each new one ends at once."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._sockets: set[socket.socket] = set()
        self._closed = False

    def add(self, sock: socket.socket) -> None:
        with self._lock:
            self._sockets.add(sock)
            closed = self._closed
        if closed:
            shut_down(sock)

    def discard(self, sock: socket.socket) -> None:
        with self._lock:
            self._sockets.discard(sock)

    def close_all(self) -> None:
        with self._lock:
            self._closed = True
            sockets = list(self._sockets)
        for sock in sockets:
            shut_down(sock)


class Deadline:
    """Limits the total time of an exchange. A socket timeout limits only one read, so a slow drip passes it."""

    def __init__(self, seconds: float) -> None:
        self._end = time.monotonic() + seconds
        self._timer = threading.Timer(seconds, self._expire)
        self._timer.daemon = True
        self._socket: socket.socket | None = None
        self.expired = False

    def __enter__(self) -> "Deadline":
        self._timer.start()
        return self

    def __exit__(
        self, _type: type[BaseException] | None, _error: BaseException | None, _traceback: TracebackType | None
    ) -> None:
        self._timer.cancel()

    def limit(self, seconds: float) -> float:
        """Return the given timeout, or less when less time is left."""
        return max(0.001, min(seconds, self._end - time.monotonic()))

    def watch(self, sock: socket.socket) -> None:
        """End this socket when the time is over."""
        self._socket = sock
        if self.expired:
            shut_down(sock)

    def _expire(self) -> None:
        self.expired = True
        if self._socket is not None:
            shut_down(self._socket)
