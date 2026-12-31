"""Keeps a Windows computer away from the real DNS and game servers.

8.8.8.8, 1.1.1.1 and the test addresses become addresses of this computer. Windows delivers a
packet for its own address itself, so a question to 8.8.8.8 reaches the fake server and never
the network. The answer names 203.0.113.10, which is also local, and is reserved for
documentation, so no router forwards it.

The resolver of Windows gets a rule that sends each question for *.nomanssky.com to the local
8.8.8.8. So a program that ignores the hosts file, or a defect that removes the redirects, reaches
the fake game server. The rule is only for these names. With other DNS servers for the whole
computer, a CI runner would lose its connection to GitHub.

All of this is proven before anything else starts.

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
GAME_NAMES = ".nomanssky.com"
# The proof of the rule needs names that a real DNS server must never see a question for. Nobody
# can own the ending .test (RFC 6761).
PROOF_NAMES = ".nms-proof.test"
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
        self._route_game_names()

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

    def _route_game_names(self) -> None:
        """Send the questions of the system for the game hosts to the fake server, and prove it.

        The first question is for a name of the proof, so no question for a game host leaves this
        computer when the rule does not work.
        """
        _remove_dns_rules()
        _powershell(
            f"Add-DnsClientNrptRule -Namespace '{GAME_NAMES}','{PROOF_NAMES}' -NameServers '{fakes.FIRST_DNS}'",
            "Clear-DnsClientCache",
        )
        if not wait_until(self._sees_question_of_the_system, 20):
            _remove_dns_rules()
            raise RuntimeError("the system does not send questions for the game hosts to the fake server")
        found = {host: _addresses_of(host) for host in fakes.HOSTS}
        if any(addresses != {fakes.UPSTREAM} for addresses in found.values()):
            raise RuntimeError(f"the game hosts lead to {found}, not to the fake game server")
        for server in self.dns:
            server.queries.clear()

    def _sees_question_of_the_system(self) -> bool:
        name = f"proof-{time.time_ns()}{PROOF_NAMES}"
        _addresses_of(name)
        return name in self.dns[0].queries

    def queries_for_game_hosts(self) -> list[str]:
        return [name for server in self.dns for name in server.queries if name.lower() in fakes.HOSTS]

    def remove(self) -> None:
        _remove_dns_rules()
        for address in ADDRESSES:
            command(SYSTEM / "netsh.exe", "interface", "ipv4", "delete", "address", LOOPBACK_INDEX, address)


def _powershell(*commands: str) -> None:
    """Run commands that are part of this file. The first error stops them."""
    script = "; ".join(["$ErrorActionPreference = 'Stop'", *commands])
    exe = SYSTEM / "WindowsPowerShell" / "v1.0" / "powershell.exe"
    done = command(exe, "-NoProfile", "-NonInteractive", "-Command", script)
    if done.returncode:
        raise RuntimeError(f"PowerShell failed: {text_of(done)}")


def _remove_dns_rules() -> None:
    _powershell(
        f"Get-DnsClientNrptRule | Where-Object {{ $_.Namespace -contains '{GAME_NAMES}' }}"
        " | Remove-DnsClientNrptRule -Force",
        "Clear-DnsClientCache",
    )


def _addresses_of(name: str) -> set[str]:
    """Ask the system. A name without an address gives an empty set."""
    try:
        return {str(found[4][0]) for found in socket.getaddrinfo(name, 443, socket.AF_INET)}
    except socket.gaierror:
        return set()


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
        return {address for host in fakes.HOSTS for address in _addresses_of(host)}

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
