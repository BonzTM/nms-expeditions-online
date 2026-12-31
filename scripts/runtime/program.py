"""The program under test: a command in a terminal, with a person at the menu.

Nothing here knows the language of the program. It depends on the program contract in
specs/0001-release-1-1-3.md: the menu numbers, the questions and "Proxy is running!".
"""

import fcntl
import os
import pwd
import re
import signal
import subprocess
import termios
import threading
import time
from collections.abc import Callable
from pathlib import Path

MENU = re.compile(r"\b4\W+Exit")
CONFIRM_INSTALL = re.compile(r"\b[Yy]/[Nn]\b|Press Enter")
CONFIRM_UNINSTALL = re.compile(r"[Tt]ype\W+uninstall\b|Press Enter")
RUNNING = "Proxy is running!"
RUN_RESULT = re.compile(rf"{re.escape(RUNNING)}|Press Enter to return")
FILE_QUESTION = re.compile(r"\(1-\d+\)")
PLAYER = pwd.getpwnam("player")


class Unexpected(Exception):
    """The program did not do what the check needs."""


def visible(text: str) -> str:
    """Remove the codes for the screen, so that a message is easy to compare."""
    return re.sub(r"\x1b\[[0-9;?]*[A-Za-z]|\x1b\(B", "", text)


def end_of(text: str) -> str:
    return " ".join(visible(text).split())[-160:]


def wait_until(condition: Callable[[], object], seconds: float) -> bool:
    deadline = time.monotonic() + seconds
    while not condition():
        if time.monotonic() > deadline:
            return False
        time.sleep(0.05)
    return True


def as_player(
    command: list[str], *, text: str = "", seconds: float = 60, cwd: str = "/"
) -> subprocess.CompletedProcess:
    return subprocess.run(
        command,
        input=text,
        capture_output=True,
        text=True,
        timeout=seconds,
        cwd=cwd,
        user=PLAYER.pw_uid,
        group=PLAYER.pw_gid,
        extra_groups=[],
        env={"PATH": os.environ["PATH"], "HOME": PLAYER.pw_dir, "TERM": "xterm", "LANG": "C.UTF-8"},
    )


class Program:
    def __init__(self, command: list[str], folder: str, answer_file: str | None = None) -> None:
        self.answer_file = answer_file
        self.file_questions = 0
        self._data = bytearray()
        self._mark = 0
        self._last_output = time.monotonic()
        self._terminal, inner = os.openpty()
        fcntl.ioctl(inner, termios.TIOCSWINSZ, b"\x32\x00\xc8\x00\x00\x00\x00\x00")  # 50 lines of 200
        self.process = subprocess.Popen(
            command,
            stdin=inner,
            stdout=inner,
            stderr=inner,
            cwd=folder,
            user=PLAYER.pw_uid,
            group=PLAYER.pw_gid,
            extra_groups=[],
            env={"PATH": os.environ["PATH"], "HOME": PLAYER.pw_dir, "TERM": "xterm", "LANG": "C.UTF-8"},
            start_new_session=True,
            preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0),
        )
        os.close(inner)
        self._reader = threading.Thread(target=self._read, daemon=True)
        self._reader.start()

    def _read(self) -> None:
        while True:
            try:
                part = os.read(self._terminal, 65536)
            except OSError:
                return
            if not part:
                return
            self._data += part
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
        found = wait_until(lambda: pattern.search(self.since(self._mark)) or self.has_ended(), seconds)
        wait_until(lambda: time.monotonic() - self._last_output > 0.15, 2)
        text = self.since(self._mark)
        if not found or not pattern.search(text):
            state = f"ended with {self.process.poll()}" if self.has_ended() else "still runs"
            raise Unexpected(
                f"no {pattern.pattern!r} after {seconds} s; the program {state}; the end is {end_of(text)!r}"
            )
        return text

    # What the person types

    def type(self, text: str) -> None:
        self._mark = self.position()
        os.write(self._terminal, text.encode())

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
        line = re.search(rf"(?m)^\D*(\d+)\W+{re.escape(self.answer_file or '')}\s*$", text)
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
        return self.process.wait(20)

    def close_terminal(self) -> None:
        os.close(self._terminal)
        self._terminal = -1

    # What the system sees

    def has_ended(self) -> bool:
        return self.process.poll() is not None

    def processes(self) -> list[int]:
        """The processes that this command started, from the outside to the inside."""
        children: dict[int, list[int]] = {}
        for stat in Path("/proc").glob("[0-9]*/stat"):
            try:
                fields = stat.read_text().rpartition(")")[2].split()
            except OSError:
                continue
            children.setdefault(int(fields[1]), []).append(int(stat.parent.name))
        found, queue = [], [self.process.pid]
        while queue:
            pid = queue.pop(0)
            found.append(pid)
            queue += children.get(pid, [])
        return found

    def main_process(self) -> int:
        """The program itself, behind the shell and sudo."""
        owners = {listener.pid for listener in self.listeners()}
        if owners:
            return owners.pop()
        return self.processes()[-1]

    def listeners(self) -> list["Listener"]:
        return find_listeners(self.processes())

    def signal(self, number: signal.Signals) -> None:
        os.kill(self.main_process(), number)

    def kill(self) -> None:
        for pid in reversed(self.processes()):
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        self.process.wait(10)
        if self._terminal >= 0:
            self.close_terminal()


class Listener:
    def __init__(self, pid: int, address: str, port: int) -> None:
        self.pid, self.address, self.port = pid, address, port

    def __repr__(self) -> str:
        return f"{self.address}:{self.port} (pid {self.pid})"


def _socket_inodes(pid: int) -> set[str]:
    inodes = set()
    try:
        for file in Path(f"/proc/{pid}/fd").iterdir():
            target = os.readlink(file)
            if target.startswith("socket:["):
                inodes.add(target[8:-1])
    except OSError:
        pass
    return inodes


def _readable_address(value: str) -> str:
    parts = [value[index : index + 8] for index in range(0, len(value), 8)]
    data = b"".join(bytes.fromhex(part)[::-1] for part in parts)
    if len(data) == 4:
        return ".".join(str(byte) for byte in data)
    return ":".join(data[index : index + 2].hex() for index in range(0, 16, 2))


def find_listeners(pids: list[int]) -> list[Listener]:
    owner = {inode: pid for pid in pids for inode in _socket_inodes(pid)}
    found = []
    for table in ("/proc/net/tcp", "/proc/net/tcp6"):
        for line in Path(table).read_text().splitlines()[1:]:
            fields = line.split()
            if fields[3] == "0A" and fields[9] in owner:
                address, _, port = fields[1].rpartition(":")
                found.append(Listener(owner[fields[9]], _readable_address(address), int(port, 16)))
    return found
