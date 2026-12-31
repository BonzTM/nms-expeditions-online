"""Keeps a Windows computer away from the real DNS and game servers.

8.8.8.8, 1.1.1.1 and the test addresses become addresses of this computer. Windows delivers a
packet for its own address itself, so a question to 8.8.8.8 reaches the fake server and never
the network. The answer names 203.0.113.10, which is also local, and is reserved for
documentation, so no router forwards it. All of this is proven before anything else starts.

As a program, it runs another command in this isolation:

    python scripts/runtime/isolation_windows.py --disposable-computer -- go test ./...

The hosts file then also redirects the four game hosts, so a lookup through the system finds this
computer. The exit code is the one of the command, 1 when the command asked a public DNS server for
a game host, and 2 when the isolation does not work.
"""

import argparse
import ctypes
import os
import socket
import struct
import subprocess
import sys
import tempfile
import time
from pathlib import Path

import fakes
from menu import wait_until

SYSTEM = Path(os.environ.get("SYSTEMROOT", r"C:\Windows"), "System32")
HOSTS_FILE = SYSTEM / "drivers" / "etc" / "hosts"
LOOPBACK_INDEX = "1"
ADDRESSES = (fakes.FIRST_DNS, fakes.SECOND_DNS, fakes.UPSTREAM, fakes.DECOY, "203.0.113.20")


def command(*arguments: object, seconds: float = 60) -> subprocess.CompletedProcess:
    return subprocess.run([str(item) for item in arguments], capture_output=True, timeout=seconds)


def text_of(done: subprocess.CompletedProcess) -> str:
    return (done.stdout + done.stderr).decode("utf-8", "replace")


def require_disposable_computer(confirmed: bool) -> None:
    if not confirmed:
        raise RuntimeError("this changes the trust store and the hosts file; read the top of the file")
    if not ctypes.windll.shell32.IsUserAnAdmin():
        raise RuntimeError("administrator rights are necessary")


class Isolation:
    """The fake servers on the real addresses. `keys` is the folder for their certificates."""

    def __init__(self, keys: Path) -> None:
        self._add_addresses()
        self.dns = [fakes.FakeDNS(fakes.FIRST_DNS), fakes.FakeDNS(fakes.SECOND_DNS)]
        self.upstream = fakes.FakeUpstream(keys)
        self._require_isolation()

    def _add_addresses(self) -> None:
        for address in ADDRESSES:
            done = command(
                *(SYSTEM / "netsh.exe", "interface", "ipv4", "add", "address", LOOPBACK_INDEX, address),
                *("255.255.255.255", "store=active", "skipassource=true"),
            )
            if done.returncode:
                raise RuntimeError(f"cannot add {address} to the loopback interface: {text_of(done)}")
        if not wait_until(lambda: all(map(_can_bind, ADDRESSES)), 20):
            raise RuntimeError("the new addresses of the loopback interface do not work")

    def _require_isolation(self) -> None:
        """Ask both DNS addresses for a name that nobody else could know."""
        for server in self.dns:
            name = f"proof-{os.getpid()}-{time.time_ns()}.test"
            labels = b"".join(bytes([len(part)]) + part.encode() for part in name.split("."))
            query = struct.pack("!6H", 7, 0x0100, 1, 0, 0, 0) + labels + b"\0" + struct.pack("!2H", 1, 1)
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as client:
                client.settimeout(5)
                client.sendto(query, (server.address, 53))
                client.recv(512)
            if name not in server.queries:
                raise RuntimeError(f"{server.address} is not local, so the real servers are reachable")
        before = len(self.upstream.connections)
        socket.create_connection((fakes.UPSTREAM, 443), 5).close()
        if not wait_until(lambda: len(self.upstream.connections) > before, 5):
            raise RuntimeError(f"{fakes.UPSTREAM} is not local")

    def queries_for_game_hosts(self) -> list[str]:
        return [name for server in self.dns for name in server.queries if name.lower() in fakes.HOSTS]

    def remove(self) -> None:
        for address in ADDRESSES:
            command(SYSTEM / "netsh.exe", "interface", "ipv4", "delete", "address", LOOPBACK_INDEX, address)


def _can_bind(address: str) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
        try:
            probe.bind((address, 0))
        except OSError:
            return False
    return True


def _redirect_game_hosts(original: bytes) -> None:
    lines = "".join(f"\r\n127.0.0.1 {host}" for host in fakes.HOSTS)
    HOSTS_FILE.write_bytes(original + lines.encode() + b"\r\n")

    def found() -> set[str]:
        return {address[4][0] for host in fakes.HOSTS for address in socket.getaddrinfo(host, 443)}

    if not wait_until(lambda: found() == {"127.0.0.1"}, 10):
        raise RuntimeError(f"the game hosts have the addresses {found()}")


def _run_isolated(arguments: list[str]) -> int:
    original = HOSTS_FILE.read_bytes()
    with tempfile.TemporaryDirectory(prefix="isolation ") as keys:
        isolation = Isolation(Path(keys))
        try:
            _redirect_game_hosts(original)
            print("isolated: the public DNS servers and the game hosts are this computer", flush=True)
            code = subprocess.run(arguments, timeout=1200).returncode
        finally:
            HOSTS_FILE.write_bytes(original)
            isolation.remove()
    if names := isolation.queries_for_game_hosts():
        print(f"the command asked a public DNS server for {names}", file=sys.stderr)
        return 1
    return code


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--disposable-computer", action="store_true")
    parser.add_argument("command", nargs="+")
    options = parser.parse_args()
    require_disposable_computer(options.disposable_computer)
    return _run_isolated(options.command)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (RuntimeError, OSError, subprocess.SubprocessError) as error:
        print(f"isolation: {type(error).__name__}: {error}", file=sys.stderr)
        sys.exit(2)
