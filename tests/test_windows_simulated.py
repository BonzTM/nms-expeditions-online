"""Windows branches that Linux can only simulate. The criteria are in specs/0001-release-1-1-3.md.

These tests prove the decisions around the Windows calls, not the calls. The release check runs the exe on Windows.
"""

import errno
import socket
import sys
import threading

import pytest

from nms_expeditions_online import app, listeners, shutdown, trust_store
from nms_expeditions_online.certificates import CA_CERT_NAME
from nms_expeditions_online.platform_utils import relaunch_parameters
from nms_expeditions_online.proxy_server import StartError, bind_problem
from nms_expeditions_online.trust_store import REMOVE_COMMAND, WindowsTrustStore

OURS = b"der " + CA_CERT_NAME.encode() + b" der"
OTHER = b"another root"


class RootStore:
    """A root store with the behavior of certutil: it deletes one certificate with the name for each call."""

    def __init__(self, *certificates, problem=None, deletes=True):
        self.certificates = list(certificates)
        self.calls = []
        self.problem = problem
        self.deletes = deletes

    def certutil(self, arguments):
        self.calls.append(list(arguments))
        if arguments[0] == "-addstore":
            with open(arguments[-1], "rb") as file:
                self.certificates.append(file.read())
        elif self.deletes and OURS in self.certificates:
            self.certificates.remove(OURS)
        return self.problem

    def open(self):
        return WindowsTrustStore(self.certutil, lambda: list(self.certificates))


def test_ac16_the_certificate_goes_in_and_out_of_the_root_store(tmp_path, monkeypatch):
    monkeypatch.setattr("tempfile.tempdir", str(tmp_path))
    root = RootStore(OTHER)
    store = root.open()
    assert store.install(OURS) is None
    assert root.certificates == [OTHER, OURS]
    assert list(tmp_path.iterdir()) == []
    assert store.remove() is None
    assert root.certificates == [OTHER]
    assert root.calls[-1] == ["-delstore", "Root", CA_CERT_NAME]


def test_ac16_all_old_certificates_are_removed_and_nothing_runs_without_one():
    root = RootStore(OURS, OTHER, OURS, OURS)
    assert root.open().remove() is None
    assert root.certificates == [OTHER]
    calls = len(root.calls)
    assert root.open().remove() is None
    assert len(root.calls) == calls


@pytest.mark.parametrize("problem", [None, "certutil stopped with code 0x5"], ids=["false-success", "failure"])
def test_ac16_a_removal_that_did_not_happen_names_the_command(problem):
    root = RootStore(OURS, problem=problem, deletes=False)
    text = root.open().remove()
    assert text is not None and REMOVE_COMMAND in text and (problem or "still in the store") in text
    assert len(root.calls) <= trust_store.MAX_REMOVALS


def test_ac16_a_failed_code_with_an_empty_store_is_a_success():
    assert RootStore(OURS, problem="certutil stopped with code 0x5").open().remove() is None


def test_ac16_a_root_store_that_cannot_be_read_names_the_command():
    def fail():
        raise OSError("access denied")

    text = WindowsTrustStore(RootStore().certutil, fail).remove()
    assert text is not None and "access denied" in text and REMOVE_COMMAND in text


@pytest.mark.skipif(sys.platform == "win32", reason="uses a shell script")
@pytest.mark.parametrize(
    ("script", "expected"),
    [
        ("exit 0", None),
        ("exit 5", "stopped with code 0x5"),
        ("exec sleep 30", "did not finish"),
        (None, "did not start"),
    ],
)
def test_ac16_the_result_of_the_process_is_checked_and_limited(tmp_path, monkeypatch, script, expected):
    path = tmp_path / "certutil.exe"
    if script:
        path.write_text(f"#!/bin/sh\n{script}\n")
        path.chmod(0o755)
    monkeypatch.setattr(trust_store, "_system32_path", lambda name: str(tmp_path / name))
    monkeypatch.setattr(trust_store, "CERTUTIL_TIMEOUT", 0.3)
    result = trust_store.run_certutil(["-delstore"])
    assert result is None if expected is None else expected in result


@pytest.mark.parametrize(("event", "handled"), [(0, False), (1, False), (2, True), (5, True), (6, True)])
def test_ac16_the_console_handler_finishes_the_cleanup_before_it_returns(event, handled):
    done = threading.Event()
    assert shutdown.handle_console_event(event, done.set) is handled
    assert done.is_set() is handled


@pytest.mark.skipif(sys.platform == "win32", reason="Windows has the real option")
def test_ac17_the_listener_claims_its_port_exclusively_on_windows(monkeypatch):
    """A harmless option plays SO_EXCLUSIVEADDRUSE, so that the system can report what was set."""
    monkeypatch.setattr(socket, "SO_EXCLUSIVEADDRUSE", socket.SO_KEEPALIVE, raising=False)
    with socket.socket() as sock:
        listeners.claim_address(sock)
        assert sock.getsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE) != 0
        assert sock.getsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR) == 0


def test_ac17_the_windows_error_of_an_exclusive_port_means_busy():
    denied = PermissionError(errno.EACCES, "access denied")
    assert "Cannot listen" in bind_problem(denied, 443)
    denied.winerror = 10013
    assert "Port 443 is already in use" in bind_problem(denied, 443)


@pytest.mark.parametrize(
    ("argv", "frozen", "expected"),
    [
        (["main.py"], False, "-m nms_expeditions_online"),
        (["main.py", "/a b/x.json"], False, '-m nms_expeditions_online "/a b/x.json"'),
        (["tool.exe"], True, ""),
        (["tool.exe", "/a b/x.json"], True, '"/a b/x.json"'),
    ],
)
@pytest.mark.skipif(sys.platform == "win32", reason="uses POSIX paths")
def test_the_relaunch_keeps_the_user_arguments(argv, frozen, expected):
    assert relaunch_parameters(argv, frozen) == expected


@pytest.mark.skipif(sys.platform == "win32", reason="uses POSIX paths")
def test_the_relaunch_makes_a_relative_path_absolute(monkeypatch, tmp_path):
    monkeypatch.chdir(tmp_path)
    assert relaunch_parameters(["tool.exe", "x.json"], True) == str(tmp_path / "x.json")


@pytest.mark.parametrize(("windows", "seconds"), [(True, 5.0), (False, 0.0)])
def test_ac17_each_start_on_windows_waits_for_the_port(monkeypatch, windows, seconds):
    """A new copy of the program also finds the port busy while the game keeps an old connection open."""
    waits = []

    class BusyProxy:
        def start(self, *, bind_timeout):
            waits.append(bind_timeout)
            raise StartError("busy")

        def stop(self):
            return None

    monkeypatch.setattr(app, "is_windows", lambda: windows)
    app.App(make_proxy=lambda _: BusyProxy(), trust_store=trust_store.NoTrustStore())._run_proxy(None)
    assert waits == [seconds]
