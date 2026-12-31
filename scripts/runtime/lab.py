"""One isolated computer with the fake servers, and the list of checks that use it."""

import json
import os
import shutil
import socket
import stat
import subprocess
import sys
import tempfile
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from pathlib import Path

import fakes
from program import PLAYER, Program, as_player, wait_until

HOSTS_FILE = Path("/etc/hosts")
HOSTS_TEXT = b"127.0.0.1\tlocalhost\n::1\tlocalhost ip6-localhost\n\n# mine\n192.0.2.7 printer.test\n"
START_MARK = "# NMS-EXPEDITIONS-ONLINE-START"
END_MARK = "# NMS-EXPEDITIONS-ONLINE-END"
ENTRIES = [f"127.0.0.1 {host}" for host in (fakes.AUTH, fakes.STATIC, fakes.DISCOVERY, fakes.REPORT)]
BLOCK = "\n".join([START_MARK, *ENTRIES, END_MARK, ""]).encode()

EXPEDITION_NAME = "SEASON_DATA_CACHE.JSON"
EXPEDITION = {
    "SeasonId": 7,
    "Hash": 9007199254740995,
    "StartTimeUTC": 1700000000,
    "EndTimeUTC": 1900000000,
    "Name": "é<&",
    "Rate": 100.5,
}
TEMPORARY_FOLDERS = (Path("/tmp"), Path("/var/tmp"), Path("/dev/shm"))
OTHER_FOLDERS = (Path("/root"), Path("/home"), Path("/etc"), Path("/run"))


class Failed(Exception):
    """The program broke the rule that a check protects."""


class Skipped(Exception):
    """The check cannot say anything about this program."""


class Check:
    def __init__(self, group: str, name: str, run: Callable[["Lab"], None]) -> None:
        self.group, self.name, self.run = group, name, run


CHECKS: list[Check] = []


def check(group: str, name: str) -> Callable[[Callable[["Lab"], None]], Callable[["Lab"], None]]:
    def add(run: Callable[["Lab"], None]) -> Callable[["Lab"], None]:
        CHECKS.append(Check(group, name, run))
        return run

    return add


def require(condition: object, reason: str) -> None:
    if not condition:
        raise Failed(reason)


class Lab:
    def __init__(self, command: list[str], folder: Path, evidence: Path) -> None:
        self.command, self.folder, self.evidence = command, folder, evidence
        self.first_dns = fakes.FakeDNS(fakes.FIRST_DNS)
        self.second_dns = fakes.FakeDNS(fakes.SECOND_DNS)
        self.upstream = fakes.FakeUpstream(Path("/verify/keys"))
        self.programs: list[Program] = []
        self.notes: list[str] = []
        self.shared: Program | None = None
        self._trust_upstream()

    def _trust_upstream(self) -> None:
        shutil.copy(self.upstream.ca_file, "/usr/local/share/ca-certificates/verify.crt")
        subprocess.run(["update-ca-certificates"], check=True, capture_output=True, timeout=60)

    # Before and after each check

    def reset(self) -> None:
        self.notes = []
        self.upstream.behavior = "normal"
        self.first_dns.behavior = self.second_dns.behavior = "answer"
        if not self.shared:
            self.write_hosts(HOSTS_TEXT)
            self.write_expeditions({EXPEDITION_NAME: EXPEDITION})

    def write_expeditions(self, files: dict[str, dict | bytes]) -> None:
        for file in self.folder.iterdir():
            if file.is_file() and file.suffix.lower() == ".json":
                file.unlink()
        for name, content in files.items():
            data = content if isinstance(content, bytes) else json.dumps(content, ensure_ascii=False).encode()
            (self.folder / name).write_bytes(data)
            os.chown(self.folder / name, PLAYER.pw_uid, PLAYER.pw_gid)

    def note(self, title: str, value: object) -> None:
        self.notes.append(f"--- {title}\n{value}\n")

    def stop_programs(self) -> None:
        for program in self.programs:
            program.kill()
        self.programs = []
        self.shared = None

    # The program

    def start(self, *arguments: str, answer_file: str | None = None, menu: bool = True) -> Program:
        program = Program([*self.command, *arguments], str(self.folder), answer_file)
        self.programs.append(program)
        if menu:
            program.wait_for_menu()
        return program

    def start_proxy(self) -> Program:
        program = self.start()
        self.install(program)
        program.run()
        return program

    def install(self, program: Program) -> None:
        """Install for a check of another rule. The checks of AC-1 and AC-2 judge the mode."""
        program.install()
        HOSTS_FILE.chmod(0o644)

    def running_proxy(self) -> Program:
        """One running proxy for all checks that only send requests."""
        if self.shared and self.shared.has_ended():
            self.stop_programs()
        if not self.shared:
            self.write_hosts(HOSTS_TEXT)
            self.write_expeditions({EXPEDITION_NAME: EXPEDITION})
            self.shared = self.start_proxy()
        return self.shared

    # The hosts file

    def write_hosts(self, data: bytes, mode: int = 0o644, owner: tuple[int, int] = (0, 0)) -> None:
        if HOSTS_FILE.is_symlink() or HOSTS_FILE.exists():
            HOSTS_FILE.unlink()
        HOSTS_FILE.write_bytes(data)
        HOSTS_FILE.chmod(mode)
        os.chown(HOSTS_FILE, *owner)

    def hosts_state(self) -> tuple[bytes, str, tuple[int, int]]:
        state = HOSTS_FILE.stat()
        value = HOSTS_FILE.read_bytes(), oct(stat.S_IMODE(state.st_mode)), (state.st_uid, state.st_gid)
        self.note("hosts file: bytes, mode, owner", value)
        return value

    def resolved(self, name: str) -> str | None:
        """Ask the system as the player. This is the second path to the hosts file."""
        words = as_player(["getent", "ahostsv4", name]).stdout.split()
        return words[0] if words else None

    def require_redirects(self) -> None:
        found = {host: self.resolved(host) for host in fakes.HOSTS}
        require(set(found.values()) == {"127.0.0.1"}, f"the player resolves {found}")

    # The game

    def talk(self, host: str, *steps: dict, **options: object) -> dict:
        talk = {"host": host, "steps": list(steps), **options}
        done = as_player([sys.executable, "-I", "/verify/player.py"], text=json.dumps(talk), seconds=90)
        require(done.returncode == 0, f"the client failed: {done.stderr[-300:]}")
        result = json.loads(done.stdout)
        self.note(f"client to {host}", json.dumps(result, indent=1)[:6000])
        return result

    def require_arrival(self, result: dict) -> None:
        """A check that something is absent proves nothing when the client was never there."""
        require(result.get("address") == "127.0.0.1", f"the client did not reach the proxy: {result['error']}")

    def ask(self, host: str, text: str, method: str = "GET", **options: object) -> dict:
        """Send one request and return its answer."""
        result = self.talk(host, {"send": text}, {"response": method}, **options)
        require(not result["error"], f"no answer: {result['error']} after {result['seconds']} s")
        return result["steps"][0] | {"seconds": result["seconds"]}

    @contextmanager
    def requests_seen(self) -> Iterator[list[tuple[str, str]]]:
        """Collect what the fake game server receives inside the block, as (head, body)."""
        before = len(self.upstream.connections)
        seen: list[tuple[str, str]] = []
        yield seen
        for connection in self.upstream.connections[before:]:
            seen += [(head.decode("latin-1"), body.decode("latin-1")) for head, body in connection.requests]
        self.note("requests at the game server", "\n\n".join(f"{head}\n\n{body[:300]!r}" for head, body in seen))

    # The files

    def files(self) -> set[Path]:
        found: set[Path] = set()
        for folder in (*TEMPORARY_FOLDERS, *OTHER_FOLDERS):
            for parent, _, names in os.walk(folder):
                found.update(Path(parent, name) for name in names)
        return found

    def require_no_key_file(self, before: set[Path]) -> None:
        """Fail for a new file with a key, or any new file in a temporary folder."""
        with tempfile.NamedTemporaryFile(dir="/root") as control:
            control.write(b"-----BEGIN PRIVATE KEY-----\n")
            control.flush()
            left = _suspicious(self.files() - before)
            require(left.pop(Path(control.name), None), "the search for key files does not work")
        self.note("new suspicious files", left)
        require(not left, f"files are left: {left}")


def _suspicious(files: set[Path]) -> dict[Path, str]:
    found = {}
    for file in files:
        try:
            data = file.read_bytes() if file.is_file() else b""
        except OSError:
            continue
        if b"PRIVATE KEY" in data:
            found[file] = "a private key"
        elif any(folder in file.parents for folder in TEMPORARY_FOLDERS):
            found[file] = "a temporary file"
    return found


def request(method: str, target: str, host: str, *headers: str, body: str = "") -> str:
    return "\r\n".join([f"{method} {target} HTTP/1.1", f"Host: {host}", *headers, "", ""]) + body


def port_is_open(port: int = 443, address: str = "127.0.0.1") -> bool:
    with socket.socket() as probe:
        probe.settimeout(1)
        return probe.connect_ex((address, port)) == 0


def port_closes(seconds: float = 10) -> bool:
    return wait_until(lambda: not port_is_open(), seconds)
