"""Uses the shipped Windows program as a player does. Only for a computer that is thrown away.

Usage: python scripts/runtime/windows.py <NMSExpeditionsOnline.exe> --disposable-computer [--only <regex>]
  EVIDENCE_DIR=<path>  keep the evidence here (default: a new temporary folder)

It needs administrator rights. It changes the hosts file, the certificate store of the machine
and the addresses of the loopback interface, and it restores them.

Isolation: 8.8.8.8, 1.1.1.1 and the test addresses become addresses of this computer. Windows
delivers a packet for its own address itself, so a question to 8.8.8.8 reaches the fake server
and never the network. The answer names 203.0.113.10, which is also local, and is reserved for
documentation, so no router forwards it. The driver proves this before the program starts.

Exit 0: every check passed. Exit 1: a check failed. Exit 2: it could not run.
"""

import argparse
import ctypes
import json
import os
import re
import shutil
import socket
import ssl
import struct
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable
from pathlib import Path

import fakes
from console_windows import ConsoleProgram, PipedProgram
from menu import Menu, end_of, wait_until
from report import CHECKS, check, require, run_check

SYSTEM = Path(os.environ.get("SYSTEMROOT", r"C:\Windows"), "System32")
HOSTS_FILE = SYSTEM / "drivers" / "etc" / "hosts"
CA_NAME = "NMS Expedition Proxy CA"
LOOPBACK_INDEX = "1"
ADDRESSES = (fakes.FIRST_DNS, fakes.SECOND_DNS, fakes.UPSTREAM, fakes.DECOY, "203.0.113.20")
EXPEDITION = {"SeasonId": 7, "Hash": 9007199254740995, "StartTimeUTC": 1, "EndTimeUTC": 2, "Name": "é<&"}


def _command(*arguments: object, seconds: float = 60) -> subprocess.CompletedProcess:
    return subprocess.run([str(item) for item in arguments], capture_output=True, timeout=seconds)


def _text(done: subprocess.CompletedProcess) -> str:
    return (done.stdout + done.stderr).decode("utf-8", "replace")


def port_is_open(port: int = 443, address: str = "127.0.0.1") -> bool:
    with socket.socket() as probe:
        probe.settimeout(3)
        return probe.connect_ex((address, port)) == 0


def proxy_cas() -> list[bytes]:
    """The certificates of the proxy that this computer trusts, read from the system store."""
    return [der for der, _, _ in ssl.enum_certificates("ROOT") if CA_NAME.encode() in der]


class Lab:
    def __init__(self, exe: Path, evidence: Path, work: Path) -> None:
        self.evidence = evidence
        self.exe = work / exe.name
        shutil.copy(exe, self.exe)
        (work / "SEASON_DATA_CACHE.JSON").write_text(json.dumps(EXPEDITION), encoding="utf-8")
        self.original_hosts = HOSTS_FILE.read_bytes()
        self.notes: list[str] = []
        self.programs: list[Menu] = []
        self._add_addresses()
        self.dns = [fakes.FakeDNS(fakes.FIRST_DNS), fakes.FakeDNS(fakes.SECOND_DNS)]
        self.upstream = fakes.FakeUpstream(work / "keys")
        self._require_isolation()
        self._change_trust("-addstore", "-f", "Root", self.upstream.ca_file)

    def _add_addresses(self) -> None:
        for address in ADDRESSES:
            done = _command(
                *(SYSTEM / "netsh.exe", "interface", "ipv4", "add", "address", LOOPBACK_INDEX, address),
                *("255.255.255.255", "store=active", "skipassource=true"),
            )
            if done.returncode:
                raise RuntimeError(f"cannot add {address} to the loopback interface: {_text(done)}")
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

    def _change_trust(self, *arguments: object) -> None:
        done = _command(SYSTEM / "certutil.exe", *arguments)
        if done.returncode:
            raise RuntimeError(f"certutil {arguments} failed: {_text(done)}")

    def restore(self) -> None:
        self.stop_programs()
        HOSTS_FILE.write_bytes(self.original_hosts)
        _command(SYSTEM / "certutil.exe", "-delstore", "Root", "trusted-ca")
        _command(SYSTEM / "certutil.exe", "-delstore", "Root", CA_NAME)
        for address in ADDRESSES:
            _command(SYSTEM / "netsh.exe", "interface", "ipv4", "delete", "address", LOOPBACK_INDEX, address)

    # For each check

    def note(self, title: str, value: object) -> None:
        self.notes.append(f"--- {title}\n{value}\n")

    def stop_programs(self) -> None:
        for program in self.programs:
            program.kill()
        self.programs = []
        if not wait_until(lambda: not port_is_open(), 10):
            raise RuntimeError("port 443 is still open, so the next check would prove nothing")

    def start(self, kind: type[PipedProgram] | type[ConsoleProgram] = PipedProgram) -> PipedProgram | ConsoleProgram:
        program = kind(self.exe)
        self.programs.append(program)
        program.wait_for_menu(60)
        return program

    def start_proxy(self, kind: type[PipedProgram] | type[ConsoleProgram] = PipedProgram) -> Menu:
        """Install through the menu, and start. Later checks leave the redirects in place."""
        if b"NMS-EXPEDITIONS-ONLINE-START" not in HOSTS_FILE.read_bytes():
            installer = self.start()
            installer.install()
            installer.leave()
        program = self.start(kind)
        program.run()
        require(proxy_cas(), "the program did not install its CA, so this proves nothing")
        return program

    def season(self) -> dict:
        """The request of the game: curl.exe of Windows uses SChannel and checks the revocation list."""
        body = self.evidence / "season.body"
        body.unlink(missing_ok=True)
        done = _command(
            *(SYSTEM / "curl.exe", "--silent", "--show-error", "--noproxy", "*", "--max-time", "30"),
            *("--output", body, "--write-out", "%{http_code} %{remote_ip}", f"https://{fakes.STATIC}/season"),
        )
        self.note("curl.exe", _text(done))
        require(done.returncode == 0, f"curl.exe failed with {done.returncode}: {end_of(_text(done))!r}")
        require(done.stdout == b"200 127.0.0.1", f"curl.exe got {done.stdout!r}")
        return json.loads(body.read_bytes())

    def require_clean_stop(self, act: Callable[[], object], program: Menu, *, ends: bool) -> None:
        """Stop while a client that says nothing holds a connection to the proxy and to the revocation list."""
        ports = [port for port in (443, 18625) if port_is_open(port)]
        silent = [socket.create_connection(("127.0.0.1", port), 5) for port in ports]
        try:
            act()
            removed = wait_until(lambda: not proxy_cas(), 15)
            closed = wait_until(lambda: not port_is_open(), 10)
            ended = wait_until(program.has_ended, 15) if ends else True
        finally:
            for client in silent:
                client.close()
        self.note("ports with a silent client; exit code", (ports, program.exit_code()))
        require(removed, "the CA is still trusted after 15 s")
        require(closed, "port 443 is still open")
        require(ended, "the program still runs")


def _can_bind(address: str) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
        try:
            probe.bind((address, 0))
        except OSError:
            return False
    return True


# The checks. They run in this order.


@check("windows", "curl.exe is the client with SChannel")
def _schannel(lab: Lab) -> None:
    text = _text(_command(SYSTEM / "curl.exe", "--version"))
    lab.note("version", text)
    require("schannel" in text.lower(), f"another TLS library: {text[:120]!r}")


@check("windows", "AC-21 a session: install, run, /season with SChannel, stop, uninstall")
def _session(lab: Lab) -> None:
    require(not proxy_cas(), "a CA of the proxy is there before the start")
    program = lab.start()
    program.install()
    text = program.run()
    lab.note("start", text)
    require(len(proxy_cas()) == 1, f"the store has {len(proxy_cas())} CAs of the proxy")
    require("PROBLEMS DETECTED" not in text, f"the self-test of the program failed: {end_of(text)!r}")
    require(lab.season() == EXPEDITION, "/season is not the expedition")
    program.stop()
    require(not proxy_cas(), "the CA is still trusted after the stop")
    require(not port_is_open(), "port 443 is still open")
    program.uninstall()
    after = HOSTS_FILE.read_bytes()
    require(after == lab.original_hosts, f"the hosts file is different: {after[-200:]!r}")
    code = program.leave()
    require(code == 0, f"the exit code is {code}")


@check("windows", "AC-15 a strict client accepts the chain for the four hosts")
def _strict_chain(lab: Lab) -> None:
    lab.start_proxy()
    for host in fakes.HOSTS:
        context = ssl.create_default_context(cadata=proxy_cas()[0])
        context.verify_flags |= ssl.VERIFY_X509_STRICT | ssl.VERIFY_X509_PARTIAL_CHAIN
        try:
            with socket.create_connection(("127.0.0.1", 443), 10) as raw:
                context.wrap_socket(raw, server_hostname=host).close()
        except ssl.SSLError as error:
            require(False, f"{host}: {error}")


@check("windows", "the program listens on loopback only")
def _loopback(lab: Lab) -> None:
    lab.start_proxy()
    lines = _text(_command(SYSTEM / "netstat.exe", "-a", "-n", "-p", "TCP")).splitlines()
    ports = [line.split()[1] for line in lines if "LISTENING" in line]
    own = [address for address in ports if address.rpartition(":")[2] in ("443", "18625")]
    lab.note("listeners", own)
    require("127.0.0.1:443" in own, f"port 443 is not in {own}")
    allowed = ("127.0.0.1", fakes.UPSTREAM, fakes.DECOY)
    require(all(item.rpartition(":")[0] in allowed for item in own), f"another address is open: {own}")
    require(not port_is_open(443, "203.0.113.20"), "another address of this computer reaches the proxy")


@check("windows", "AC-16 Enter removes the CA and closes the port")
def _stop_enter(lab: Lab) -> None:
    program = lab.start_proxy()
    lab.require_clean_stop(lambda: program.type("\n"), program, ends=False)


@check("windows", "AC-16 Ctrl+Break removes the CA and closes the port")
def _stop_break(lab: Lab) -> None:
    program = lab.start_proxy(ConsoleProgram)
    lab.require_clean_stop(program.press_ctrl_break, program, ends=True)


@check("windows", "AC-16 Ctrl+C removes the CA and closes the port")
def _stop_ctrl_c(lab: Lab) -> None:
    program = lab.start_proxy(ConsoleProgram)
    lab.require_clean_stop(lambda: program.type("\x03"), program, ends=False)


@check("windows", "AC-16 a closed console window removes the CA and closes the port")
def _stop_close(lab: Lab) -> None:
    program = lab.start_proxy(ConsoleProgram)
    lab.require_clean_stop(program.close_window, program, ends=True)


def _crash(lab: Lab) -> None:
    lab.start_proxy()
    lab.stop_programs()
    require(proxy_cas(), "the crash left no CA, so this proves nothing")


@check("windows", "AC-16 the next start removes the CA of a crash")
def _crash_then_start(lab: Lab) -> None:
    _crash(lab)
    old = proxy_cas()[0]
    program = lab.start_proxy()
    require(old not in proxy_cas(), "the old CA is still trusted")
    program.stop()
    require(not proxy_cas(), "a CA is still trusted after the stop")


@check("windows", "AC-16 uninstall removes the CA of a crash")
def _crash_then_uninstall(lab: Lab) -> None:
    _crash(lab)
    lab.start().uninstall()
    require(not proxy_cas(), "the CA is still trusted")


def _add_busy_port(address: str) -> None:
    @check("windows", f"AC-17 a program on {address}:443 stops the start")
    def _run(lab: Lab) -> None:
        installer = lab.start()
        installer.install()
        with socket.create_server((address, 443)):
            running, text = installer.choose_run(60)
            require(not running, "the proxy claims to run on a port of another program")
            require("443" in text, f"the message does not name the port: {end_of(text)!r}")
        require(not proxy_cas(), "the failed start left its CA")
        require(wait_until(lambda: not port_is_open(), 5), "the failed start left a listener")
        installer.type("\n")
        installer.wait_for_menu()
        installer.run()
        require(lab.season() == EXPEDITION, "the next start does not work")


_add_busy_port("127.0.0.1")


@check("windows", "nothing is left after the last uninstall")
def _nothing_left(lab: Lab) -> None:
    lab.start_proxy()
    lab.stop_programs()
    program = lab.start()
    program.uninstall()
    require(program.leave() == 0, "the exit code is not 0")
    require(HOSTS_FILE.read_bytes() == lab.original_hosts, "the hosts file is different")
    require(not proxy_cas(), "the CA is still trusted")
    require(not port_is_open(), "port 443 is still open")


def _run_all(lab: Lab, only: str) -> int:
    lines = []
    for item in CHECKS:
        if not re.search(only, item.name):
            continue
        lab.notes = []

        def details() -> str:
            consoles = "\n".join(program.output for program in lab.programs)
            return "\n".join([*lab.notes, "--- the console", consoles])

        lines.append(run_check(item, lab, lab.evidence, details))
        lab.stop_programs()
        _command(SYSTEM / "certutil.exe", "-delstore", "Root", CA_NAME)
    (lab.evidence / "results.tsv").write_text("\n".join(lines) + "\n", encoding="utf-8")
    counts = {status: sum(line.startswith(status) for line in lines) for status in ("PASS", "FAIL", "SKIP")}
    if not lines:
        raise RuntimeError(f"no check has a name like {only!r}")
    print(f"{len(lines)} checks: {counts['PASS']} passed, {counts['FAIL']} failed, {counts['SKIP']} skipped")
    print(f"evidence: {lab.evidence}")
    return 1 if counts["FAIL"] else 0


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--disposable-computer", action="store_true")
    parser.add_argument("--only", default="", help="run only the checks whose name matches this expression")
    options = parser.parse_args()
    if not options.disposable_computer:
        raise RuntimeError("this changes the trust store and the hosts file; read the top of the file")
    if not ctypes.windll.shell32.IsUserAnAdmin():
        raise RuntimeError("administrator rights are necessary")
    if port_is_open():
        raise RuntimeError("another program uses port 443")
    evidence = Path(os.environ.get("EVIDENCE_DIR") or tempfile.mkdtemp(prefix="verify-evidence-")).resolve()
    evidence.mkdir(parents=True, exist_ok=True)
    # The exe can stay locked for a moment after its end, so a rest of this folder is not an error.
    with tempfile.TemporaryDirectory(prefix="verify work ", ignore_cleanup_errors=True) as work:
        lab = Lab(options.exe.resolve(strict=True), evidence, Path(work))
        try:
            return _run_all(lab, options.only)
        finally:
            lab.restore()


if __name__ == "__main__":
    # The names of the checks and the evidence are UTF-8, whatever the code page of the console is.
    sys.stdout.reconfigure(encoding="utf-8")
    try:
        sys.exit(main())
    except (RuntimeError, OSError, subprocess.SubprocessError) as error:
        print(f"verify-runtime: {type(error).__name__}: {error}", file=sys.stderr)
        sys.exit(2)
