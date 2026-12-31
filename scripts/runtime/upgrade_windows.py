"""AC-26 and AC-30 on Windows. Only for a computer that is thrown away.

Usage: python scripts/runtime/upgrade_windows.py <Go exe> <exe of 1.1.3> --disposable-computer [--only <regex>]
  EVIDENCE_DIR=<path>  keep the evidence here (default: a new temporary folder)

AC-26: Windows asks for administrator rights before it starts the Go program. When something bypasses
this question, the program changes nothing.
AC-30: each of the two programs removes the redirects and the CA that a killed proxy of the other
one left. windows.py has the isolation, and the checks that every exe must pass.

Exit 0: every check passed. Exit 1: a check failed. Exit 2: it could not run.
"""

import argparse
import ssl
import subprocess
from pathlib import Path

from isolation_windows import HOSTS_FILE, require_disposable_computer
from menu import visible
from report import check, require
from standard_user_windows import run_without_rights
from windows import EXPEDITION, Lab, finish, port_is_open, proxy_cas, run_group

CHECK_COUNT = 5
GO, OLD = "the Go program", "1.1.3"
ERROR_ELEVATION_REQUIRED = 740  # winerror.h: "The requested operation requires elevation."
MARKER = b"NMS-EXPEDITIONS-ONLINE-START"
EARLIER, LATER = b"\r\n192.0.2.7 printer.test\r\n", b"192.0.2.9 later.test\r\n"


def _roots() -> set[bytes]:
    return {der for der, _, _ in ssl.enum_certificates("ROOT")}


def _require_no_lost_root(before: set[bytes]) -> None:
    """Windows can add a root at any time, so only a lost one counts."""
    require(len(before) > 1, "the root store was empty, so this proves nothing")
    lost = before - _roots()
    require(not lost, f"{len(lost)} other certificates are gone")


@check("upgrade", "AC-26 without administrator rights the program ends with 1 and changes nothing")
def _without_rights(lab: Lab) -> None:
    install = "1\ny\n\n4\n"
    hosts, roots = HOSTS_FILE.read_bytes(), _roots()
    refused = _error_of_a_normal_start(lab, install)
    require(refused == ERROR_ELEVATION_REQUIRED, f"a normal start gives the error {refused}, not 740")
    result = run_without_rights(lab.exe, install)
    lab.note("code, output, elevated", result)
    require(not result.elevated, "the program had administrator rights, so this proves nothing")
    require(result.code == 1, f"the exit code is {result.code}")
    require("must be run as administrator" in result.output, f"no reason: {result.output[-200:]!r}")
    require(HOSTS_FILE.read_bytes() == hosts, "the hosts file changed")
    require(not proxy_cas(), "a CA of the proxy is there")
    _require_no_lost_root(roots)
    # The control: with rights, the same keys change the hosts file.
    done = subprocess.run([lab.exe], input=install.encode(), capture_output=True, timeout=60)
    lab.note("with rights", (done.returncode, visible(done.stdout.decode("utf-8", "replace"))))
    require(MARKER in HOSTS_FILE.read_bytes(), "the same input does not install with rights, so this proves nothing")
    lab.start().uninstall()
    require(HOSTS_FILE.read_bytes() == hosts, "the uninstall changed another line")


def _error_of_a_normal_start(lab: Lab, text: str) -> int | None:
    """Start the exe as a program without administrator rights does. None means that it started."""
    try:
        lab.note("a normal start: code, output, elevated", run_without_rights(lab.exe, text, ignore_manifest=False))
    except OSError as error:
        lab.note("a normal start", error)
        return error.winerror
    return None


def _leave_everything(lab: Lab, name: str) -> tuple[bytes, set[bytes], bytes]:
    """Kill the program while its proxy runs. Return what must stay, and the CA that must go."""
    HOSTS_FILE.write_bytes(lab.original_hosts.rstrip(b"\r\n") + EARLIER)
    roots = _roots()
    lab.exe = lab.installed[name]
    lab.start_proxy()
    lab.stop_programs()
    require(len(proxy_cas()) == 1, f"{len(proxy_cas())} CAs are left, so this proves nothing")
    installed = HOSTS_FILE.read_bytes()
    require(MARKER in installed, "no block is left, so this proves nothing")
    HOSTS_FILE.write_bytes(installed + LATER)
    lab.note(f"the hosts file after {name}", HOSTS_FILE.read_bytes())
    return lab.original_hosts.rstrip(b"\r\n") + EARLIER + LATER, roots, proxy_cas()[0]


def _require_only_user_data(lab: Lab, hosts: bytes, roots: set[bytes]) -> None:
    data = HOSTS_FILE.read_bytes()
    lab.note("the hosts file at the end", data)
    require(data == hosts, f"the hosts file is different: {data[-200:]!r}")
    require(not proxy_cas(), "a CA of the proxy is still trusted")
    _require_no_lost_root(roots)


def _add_pair(old: str, new: str) -> None:
    @check("upgrade", f"AC-30 {new} uninstalls the block and the CA of a killed {old}")
    def _uninstall(lab: Lab) -> None:
        hosts, roots, _ = _leave_everything(lab, old)
        lab.exe = lab.installed[new]
        lab.start().uninstall()
        _require_only_user_data(lab, hosts, roots)

    @check("upgrade", f"AC-30 {new} starts with the block and removes the CA of a killed {old}")
    def _start(lab: Lab) -> None:
        hosts, roots, ca = _leave_everything(lab, old)
        lab.exe = lab.installed[new]
        program = lab.start_proxy()
        require(ca not in proxy_cas(), "the old CA is still trusted while the proxy runs")
        require(lab.season() == EXPEDITION, "/season is not the expedition")
        program.stop()
        require(not port_is_open(), "port 443 is still open")
        program.uninstall()
        _require_only_user_data(lab, hosts, roots)


_add_pair(OLD, GO)
_add_pair(GO, OLD)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("go_exe", type=Path)
    parser.add_argument("old_exe", type=Path)
    parser.add_argument("--disposable-computer", action="store_true")
    parser.add_argument("--only", default="", help="run only the checks whose name matches this expression")
    options = parser.parse_args()
    require_disposable_computer(options.disposable_computer)
    return run_group({GO: options.go_exe, OLD: options.old_exe}, "upgrade", CHECK_COUNT, options.only)


if __name__ == "__main__":
    finish(main)
