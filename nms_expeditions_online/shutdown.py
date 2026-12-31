"""Turn signals and Windows console events into an orderly stop."""

import signal
import sys
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from types import FrameType

# https://learn.microsoft.com/windows/console/handlerroutine
# Only services receive the logoff and shutdown events. Windows ends this program without a message then, and the
# next start removes the certificate. They are handled in case a system does send them.
CTRL_CLOSE_EVENT = 2
CTRL_LOGOFF_EVENT = 5
CTRL_SHUTDOWN_EVENT = 6

SIGNAL_NAMES = ("SIGINT", "SIGTERM", "SIGHUP", "SIGBREAK")
WAKE_INTERVAL = 0.2


class Terminated(SystemExit):
    """A signal asks the program to end. The exit code is 128 plus the signal number."""

    def __init__(self, number: int) -> None:
        super().__init__(128 + number)


class StopSignals:
    """Raises KeyboardInterrupt or Terminated in the main thread, but never into a cleanup.

    The first signal raises and also holds all later ones. So a cleanup in `finally` starts with the signals
    already held, and no second Ctrl+C can stop it. The code that catches the exception calls release().
    """

    def __init__(self) -> None:
        self._held = False
        self._pending: int | None = None

    def install(self) -> None:
        for name in SIGNAL_NAMES:
            number = getattr(signal, name, None)
            # nohup ignores SIGHUP on purpose.
            if number is None or (name == "SIGHUP" and signal.getsignal(number) is signal.SIG_IGN):
                continue
            signal.signal(number, self._receive)

    def hold(self) -> None:
        """Keep signals back until release()."""
        self._held = True

    def release(self) -> None:
        """Raise for signals again. A held request to terminate raises now. A held Ctrl+C is forgotten."""
        self._held = False
        if self._pending is not None:
            self._held = True
            raise Terminated(self._pending)

    def _receive(self, number: int, _frame: FrameType | None) -> None:
        if number != signal.SIGINT:
            self._pending = number
        if self._held:
            return
        self._held = True
        raise KeyboardInterrupt if number == signal.SIGINT else Terminated(number)


@contextmanager
def interruptible_read() -> Iterator[None]:
    """Let a signal end a blocking read of the main thread within a moment.

    Python only notes a signal that arrives just before the read starts, and the read then waits for the user.
    A periodic SIGALRM interrupts the read, so that Python acts on the note and continues the read otherwise.
    Windows has no such timer. Its console events arrive in a thread of their own, see watch_console().
    """
    if sys.platform == "win32":
        yield
        return
    signal.signal(signal.SIGALRM, lambda _number, _frame: None)
    signal.setitimer(signal.ITIMER_REAL, WAKE_INTERVAL, WAKE_INTERVAL)
    try:
        yield
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)


def handle_console_event(event: int, cleanup: Callable[[], object]) -> bool:
    """Do the cleanup when the console closes. Windows ends the process as soon as this returns True."""
    if event not in (CTRL_CLOSE_EVENT, CTRL_LOGOFF_EVENT, CTRL_SHUTDOWN_EVENT):
        return False
    cleanup()
    return True


def watch_console(cleanup: Callable[[], object]) -> object:
    """Call cleanup when the Windows console closes. The caller must keep the returned object alive.

    Call this after StopSignals.install(). Windows asks the newest handler first, and the C runtime would turn the
    event into SIGBREAK and end the process before the main thread runs again.
    """
    if sys.platform == "win32":
        import ctypes
        from ctypes import wintypes

        routine = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.DWORD)(lambda event: handle_console_event(event, cleanup))
        if not ctypes.windll.kernel32.SetConsoleCtrlHandler(routine, True):
            raise OSError("Windows refused the handler for a closed console")
        return routine
    return None
