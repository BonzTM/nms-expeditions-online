"""The menu of the program under test, for both runtime drivers.

Nothing here knows the language of the program. It depends on the program contract in
specs/0001-release-1-1-3.md: the menu numbers, the questions and "Proxy is running!".
"""

import re
import time
from collections.abc import Callable

MENU = re.compile(r"\b4\W+Exit")
CONFIRM_INSTALL = re.compile(r"\b[Yy]/[Nn]\b|Press Enter")
CONFIRM_UNINSTALL = re.compile(r"[Tt]ype\W+uninstall\b|Press Enter")
RUNNING = "Proxy is running!"
RUN_RESULT = re.compile(rf"{re.escape(RUNNING)}|Press Enter to return")
FILE_QUESTION = re.compile(r"\(1-\d+\)")


class Unexpected(Exception):
    """The program did not do what the check needs."""


def visible(text: str) -> str:
    """Remove the codes for the screen, so that a message is easy to compare."""
    text = re.sub(r"\x1b\[\d*C", " ", text)  # A Windows console can move the cursor instead of a space.
    return re.sub(r"\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07]*\x07|\x1b\(B", "", text)


def end_of(text: str) -> str:
    return " ".join(visible(text).split())[-160:]


def wait_until(condition: Callable[[], object], seconds: float) -> bool:
    deadline = time.monotonic() + seconds
    while not condition():
        if time.monotonic() > deadline:
            return False
        time.sleep(0.05)
    return True


class Menu:
    """A person at the menu. A subclass starts the program and carries the bytes."""

    def __init__(self, answer_file: str | None = None) -> None:
        self.answer_file = answer_file
        self.file_questions = 0
        self._data = bytearray()
        self._mark = 0
        self._last_output = time.monotonic()

    def _write(self, data: bytes) -> None:
        raise NotImplementedError

    def exit_code(self) -> int | None:
        """Return None while the program runs."""
        raise NotImplementedError

    def has_ended(self) -> bool:
        return self.exit_code() is not None

    def _receive(self, data: bytes) -> None:
        self._data += data
        self._last_output = time.monotonic()

    # What the person sees

    @property
    def output(self) -> str:
        return bytes(self._data).decode("utf-8", "replace")

    def position(self) -> int:
        return len(self.output)

    def since(self, position: int) -> str:
        return self.output[position:]

    def _wait_for(self, pattern: re.Pattern[str], seconds: float) -> str:
        """Return the output since the last key, when it has the pattern and is complete."""
        found = wait_until(lambda: pattern.search(visible(self.since(self._mark))) or self.has_ended(), seconds)
        wait_until(lambda: time.monotonic() - self._last_output > 0.15, 2)
        text = visible(self.since(self._mark))
        if not found or not pattern.search(text):
            state = f"ended with {self.exit_code()}" if self.has_ended() else "still runs"
            raise Unexpected(
                f"no {pattern.pattern!r} after {seconds} s; the program {state}; the end is {end_of(text)!r}"
            )
        return text

    # What the person types

    def type(self, text: str) -> None:
        self._mark = self.position()
        self._write(text.encode())

    def _wait_and_choose_file(self, pattern: re.Pattern[str], seconds: float) -> str:
        """Wait for a text. Answer the question about the file when it comes first."""
        either = re.compile(f"{pattern.pattern}|{FILE_QUESTION.pattern}")
        while not pattern.search(text := self._wait_for(either, seconds)):
            self._choose_file(text)
        return text

    def wait_for_menu(self, seconds: float = 20) -> str:
        return self._wait_and_choose_file(MENU, seconds)

    def _choose_file(self, text: str) -> None:
        self.file_questions += 1
        if self.file_questions > 20:
            raise Unexpected("the program asks for the file again and again")
        line = re.search(rf"(?m)^\D*(\d+)\W+{re.escape(self.answer_file or '')}(?=\s)", text)
        if not self.answer_file or not line:
            raise Unexpected(f"the question about the file does not list {self.answer_file!r}: {end_of(text)!r}")
        self.type(f"{line[1]}\n")

    def _confirmed(self, key: str, question: re.Pattern[str], answer: str) -> str:
        self.type(f"{key}\n")
        text = self._wait_and_choose_file(question, 20)
        if "Press Enter" not in text:
            self.type(f"{answer}\n")
            text += self._wait_for(re.compile("Press Enter"), 20)
        self.type("\n")
        self.wait_for_menu()
        return text

    def install(self) -> str:
        return self._confirmed("1", CONFIRM_INSTALL, "y")

    def uninstall(self) -> str:
        return self._confirmed("3", CONFIRM_UNINSTALL, "uninstall")

    def choose_run(self, seconds: float = 45) -> tuple[bool, str]:
        """Return whether the proxy runs, and the text of the start."""
        self.type("2\n")
        text = self._wait_and_choose_file(RUN_RESULT, seconds)
        return RUNNING in text, text

    def run(self) -> str:
        running, text = self.choose_run()
        if not running:
            raise Unexpected(f"the proxy did not start: {end_of(text)!r}")
        return text

    def stop(self) -> str:
        self.type("\n")
        text = self._wait_for(re.compile("Press Enter"), 20)
        self.type("\n")
        self.wait_for_menu()
        return text

    def leave(self) -> int:
        self.type("4\n")
        wait_until(self.has_ended, 20)
        code = self.exit_code()
        if code is None:
            raise Unexpected("the program still runs 20 s after 4 (exit)")
        return code
