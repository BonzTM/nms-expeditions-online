"""AC-16, AC-17, AC-19 and the exit codes: how the program starts and stops."""

import signal
import socket
import subprocess
import time
from collections.abc import Callable
from pathlib import Path

from fakes import STATIC
from lab import (
    BLOCK,
    HOSTS_FILE,
    HOSTS_TEXT,
    Lab,
    port_closes,
    port_is_open,
    request,
)
from menu import end_of, visible, wait_until
from program import PLAYER, Program
from report import check, require


@check("life", "a session: install, run, /season, stop, uninstall, exit code 0")
def _session(lab: Lab) -> None:
    before = lab.hosts_state()
    program = lab.start()
    program.install()
    program.run()
    lab.require_redirects()
    answer = lab.ask(STATIC, request("GET", "/season", STATIC))
    require(answer["status"] == 200, f"the status is {answer['status']}")
    program.stop()
    require(port_closes(), "the port stays open after the stop")
    program.uninstall()
    require(lab.hosts_state() == before, "the hosts file is different")
    code = program.leave()
    require(code == 0, f"the exit code is {code}")


@check("life", "the exit code is 1 without root")
def _without_root(lab: Lab) -> None:
    """Start the same process that sudo started, as the player."""
    program = lab.start()
    pid = program.main_process()
    command = Path(f"/proc/{pid}/cmdline").read_bytes().decode().split("\0")[:-1]
    folder = str(Path(f"/proc/{pid}/cwd").resolve())
    require(Path(f"/proc/{pid}").stat().st_uid == 0, "the program does not run as root, so this proves nothing")
    done = subprocess.run(
        command,
        cwd=folder,
        user=PLAYER.pw_uid,
        group=PLAYER.pw_gid,
        extra_groups=[],
        stdin=subprocess.DEVNULL,
        capture_output=True,
        text=True,
        timeout=20,
    )
    lab.note("command, exit code, output", (command, done.returncode, done.stdout, done.stderr))
    require(done.returncode == 1, f"the exit code is {done.returncode}")
    require(HOSTS_FILE.read_bytes() == HOSTS_TEXT, "the hosts file changed")


@check("life", "the program listens on loopback only")
def _loopback(lab: Lab) -> None:
    program = lab.start_proxy()
    listeners = program.listeners()
    lab.note("listeners", listeners)
    require(any(listener.port == 443 for listener in listeners), "the program has no listener on port 443")
    outside = [item for item in listeners if item.address not in ("127.0.0.1", ":".join(["0000"] * 7 + ["0001"]))]
    require(not outside, f"the program listens on {outside}")
    require(not port_is_open(443, "203.0.113.20"), "another address of this computer reaches the proxy")


@check("life", "no key file is left while the proxy runs and after it")
def _no_keys(lab: Lab) -> None:
    before = lab.files()
    program = lab.start_proxy()
    lab.require_no_key_file(before)
    program.stop()
    lab.require_no_key_file(before)


# AC-16


def _press_enter(program: Program) -> None:
    program.type("\n")


def _press_ctrl_c(program: Program) -> None:
    program.type("\x03")


def _add_stop(title: str, act: Callable[[Program], None], *, ends: bool) -> None:
    @check("stop", f"AC-16 {title} closes the port and leaves nothing")
    def _run(lab: Lab) -> None:
        before = lab.files()
        program = lab.start_proxy()
        own = {listener.port for listener in program.listeners()}
        silent = [socket.create_connection(("127.0.0.1", port), 5) for port in own]
        try:
            act(program)
            require(port_closes(), "port 443 is still open after 10 s")
            require(wait_until(lambda: program.has_ended() or not program.listeners(), 10), "a listener is left")
            if ends:
                require(wait_until(program.has_ended, 10), "the program still runs after 10 s")
        finally:
            for client in silent:
                client.close()
        lab.note("exit code", program.process.poll())
        require("Traceback" not in program.output, "the program shows a traceback")
        lab.require_no_key_file(before)


_add_stop("Enter", _press_enter, ends=False)
_add_stop("Ctrl+C", _press_ctrl_c, ends=False)
_add_stop("SIGTERM", lambda program: program.signal(signal.SIGTERM), ends=True)
_add_stop("SIGHUP", lambda program: program.signal(signal.SIGHUP), ends=True)
_add_stop("a closed terminal", Program.close_terminal, ends=True)


@check("stop", "AC-16 Ctrl+C during the start leaves nothing")
def _interrupt_start(lab: Lab) -> None:
    lab.write_hosts(HOSTS_TEXT + BLOCK)
    lab.first_dns.behavior = lab.second_dns.behavior = "silent"
    before = lab.files()
    program = lab.start()
    program.type("2\n")
    require(wait_until(lambda: lab.first_dns.queries, 10), "the start did not begin")
    time.sleep(0.3)
    program.type("\x03")
    time.sleep(2)
    require(not program.listeners() and not port_is_open(), "a listener is left")
    require("Traceback" not in program.output, "the program shows a traceback")
    lab.require_no_key_file(before)


@check("stop", "AC-19 after a stop the console says that the redirects remain")
def _reminder(lab: Lab) -> None:
    text = visible(lab.start_proxy().stop()).lower()
    lab.require_redirects()
    require("offline" in text and "uninstall" in text, f"the reminder is missing: {end_of(text)!r}")


# AC-17


@check("life", "AC-17 a busy port stops the start, and the next start works")
def _busy_port(lab: Lab) -> None:
    before = lab.files()
    program = lab.start()
    lab.install(program)
    with socket.create_server(("127.0.0.1", 443)):
        running, text = program.choose_run()
        require(not running, "the proxy claims to run on a port of another program")
        require("443" in text, f"the message does not name the port: {end_of(text)!r}")
        require("Traceback" not in text, "the program shows a traceback")
        require(not program.listeners(), f"the program still listens on {program.listeners()}")
        lab.require_no_key_file(before)
    program.type("\n")
    program.wait_for_menu()
    program.run()
    answer = lab.ask(STATIC, request("GET", "/season", STATIC))
    require(answer["status"] == 200, f"the status is {answer['status']}")
