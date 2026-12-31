"""Questions on the console. No answer, Ctrl+C or a closed input never shows a traceback."""

import os

from nms_expeditions_online.console import say
from nms_expeditions_online.platform_utils import enable_escape_sequences
from nms_expeditions_online.shutdown import StopSignals, interruptible_read


class Prompts:
    """Reads answers from standard input, so that another program can pipe them."""

    def __init__(self, signals: StopSignals) -> None:
        self._signals = signals

    def ask(self, question: str) -> str | None:
        """Return the answer without outer spaces, or None after Ctrl+C or the end of the input."""
        try:
            with interruptible_read():
                return input(question).strip()
        except (EOFError, OSError, ValueError):
            say()
        except KeyboardInterrupt:
            say()
            self._signals.release()
        return None

    def wait_for_enter(self) -> None:
        """Wait for Enter or the end of the input. Ctrl+C raises, because the caller must clean up then."""
        try:
            with interruptible_read():
                input()
        except (EOFError, OSError, ValueError):
            pass

    def pause(self) -> None:
        self.ask("Press Enter to return to menu...")


def clear_screen() -> None:
    """Clear a real console without a shell. A pipe gets no control characters."""
    try:
        is_console = os.isatty(1)
    except OSError:
        return
    if is_console:
        say("\033[2J\033[H" if enable_escape_sequences() else "\n" * 30)
