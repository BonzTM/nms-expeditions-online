"""The program under test on Linux: a command in a terminal, started by the player."""

import fcntl
import os
import pwd
import signal
import subprocess
import termios
import threading
from pathlib import Path

from menu import Menu

PLAYER = pwd.getpwnam("player")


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


class Program(Menu):
    def __init__(self, command: list[str], folder: str, answer_file: str | None = None) -> None:
        super().__init__(answer_file)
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
            self._receive(part)

    def _write(self, data: bytes) -> None:
        os.write(self._terminal, data)

    def exit_code(self) -> int | None:
        return self.process.poll()

    def close_terminal(self) -> None:
        os.close(self._terminal)
        self._terminal = -1

    # What the system sees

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
