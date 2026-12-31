"""The whole program, driven like a user does it. The criteria are in specs/0001-release-1-1-3.md.

Stand-ins: the hosts file is a temporary file, the trust store is a file, DNS returns loopback.
"""

import json
import os
import random
import select
import signal
import socket
import subprocess
import sys
import threading
import time
from pathlib import Path

import pytest

from tests.fake_upstream import AUTH, STATIC, reply
from tests.wire import GameClient, request

pytestmark = pytest.mark.skipif(os.name == "nt", reason="the driver uses POSIX signals and terminals")

ROOT = Path(__file__).parent.parent
ORIGINAL_HOSTS = "127.0.0.1 localhost\n"
READY = "Press Enter to stop the proxy"
REMINDER = "stay offline until you run the proxy again or uninstall"
PAUSE = "Press Enter to return to menu..."


def free_port():
    """Return a free port below the range that the system gives to clients, so that nobody takes it meanwhile."""
    for _ in range(100):
        port = random.randrange(20000, 32000)
        with socket.socket() as sock:
            if sock.connect_ex(("127.0.0.1", port)) != 0:
                return port
    raise AssertionError("no free port")


class Program:
    """A running program with its input, its output so far and its files."""

    def __init__(self, state, config, *arguments, terminal=False):
        self.state = state
        self.config = config
        self.output = ""
        self._hung_up = False
        self._changed = threading.Condition()
        path = state / "config.json"
        path.write_text(json.dumps(config))
        command = [sys.executable, "-m", "tests.harness_program", str(path), *map(str, arguments)]
        if terminal:
            main, other = os.openpty()
            self.process = subprocess.Popen(
                command,
                cwd=ROOT,
                stdin=other,
                stdout=other,
                stderr=other,
                start_new_session=True,
                preexec_fn=_own_terminal,
            )
            os.close(other)
            self._read, self._write = main, main
        else:
            self.process = subprocess.Popen(
                command, cwd=ROOT, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT
            )
            self._read, self._write = self.process.stdout.fileno(), self.process.stdin.fileno()
        self._reader = threading.Thread(target=self._collect, daemon=True)
        self._reader.start()

    def _collect(self):
        while not self._hung_up:
            if not select.select([self._read], [], [], 0.05)[0]:
                continue
            try:
                data = os.read(self._read, 65536)
            except OSError:
                data = b""
            with self._changed:
                self.output += data.decode(errors="replace").replace("\r\n", "\n")
                self._changed.notify_all()
            if not data:
                return

    def type(self, text):
        os.write(self._write, text.encode())

    def hang_up(self):
        """Close the terminal, as a window manager does it."""
        self._hung_up = True
        self._reader.join(5)
        os.close(self._read)

    def close_input(self):
        self.process.stdin.close()

    def wait_for(self, text, timeout=20):
        """Wait until the text appears after what an earlier call found."""
        with self._changed:
            start = getattr(self, "_position", 0)
            assert self._changed.wait_for(lambda: text in self.output[start:], timeout), self.output
            self._position = self.output.index(text, start) + len(text)

    def finish(self, timeout=10):
        """Wait for the end. Return the exit code."""
        code = self.process.wait(timeout)
        self._reader.join(5)
        assert "Traceback" not in self.output, self.output
        return code

    def start_proxy(self):
        self.wait_for("Choice: ")
        self.type("2\n")
        self.wait_for(READY)

    @property
    def trusted(self):
        return (self.state / "trusted.der").exists()

    def is_listening(self, name="port"):
        with socket.socket() as sock:
            sock.settimeout(1)
            return sock.connect_ex(("127.0.0.1", self.config[name])) == 0


def _own_terminal():
    import fcntl
    import termios

    fcntl.ioctl(0, termios.TIOCSCTTY, 0)


@pytest.fixture
def launch(tmp_path, upstream):
    """Start programs that share one computer: one hosts file, one trust store and one application directory."""
    programs = []
    state = tmp_path / "state"
    (state / "app").mkdir(parents=True)
    (state / "hosts").write_text(ORIGINAL_HOSTS)
    (state / "app" / "a.JSON").write_text('{"SeasonId": 7}')
    config = {
        "state": str(state),
        "port": free_port(),
        "crl_port": free_port(),
        "upstream_port": upstream.port,
        "upstream_ca": str(upstream.ca_path),
    }

    def start(*arguments, terminal=False, installed=True, **options):
        if installed:
            from nms_expeditions_online import hosts

            lines = [ORIGINAL_HOSTS.strip(), hosts.SENTINEL_START, *hosts.HOSTS_ENTRIES, hosts.SENTINEL_END]
            (state / "hosts").write_text("\n".join(lines) + "\n")
        programs.append(Program(state, config | options, *arguments, terminal=terminal))
        return programs[-1]

    start.state = state
    yield start
    for program in programs:
        if program.process.poll() is None:
            program.process.kill()
        program.process.wait()
        program._reader.join(5)
        if program.process.stdin:
            program.process.stdin.close()
            program.process.stdout.close()
        elif not program._hung_up:
            os.close(program._read)


# --- The program contract ---


def test_contract_install_run_season_stop_uninstall_exit(launch):
    program = launch(installed=False)
    program.wait_for("Not installed")
    program.wait_for("Choice: ")
    program.type("1\n")
    program.wait_for("Continue? (y/n): ")
    program.type("y\n")
    program.wait_for("Hosts file updated successfully.")
    program.wait_for(PAUSE)
    program.type("\n")
    program.wait_for("INSTALLED")
    program.start_proxy()
    assert "Proxy is running!" in program.output
    assert program.trusted and program.is_listening()
    program.type("\n")
    program.wait_for("Proxy stopped.")
    program.wait_for(REMINDER)
    assert not program.trusted and not program.is_listening()
    program.wait_for(PAUSE)
    program.type("\n")
    program.wait_for("Choice: ")
    program.type("3\n")
    program.wait_for("Type 'uninstall' to confirm: ")
    program.type("uninstall\n")
    program.wait_for("Hosts file restored successfully.")
    program.wait_for(PAUSE)
    program.type("\n")
    program.wait_for("Choice: ")
    program.type("4\n")
    assert program.finish() == 0
    assert (launch.state / "hosts").read_text() == ORIGINAL_HOSTS


def test_contract_all_answers_in_one_pipe(launch):
    """A driver can write all input at once."""
    program = launch(installed=False)
    program.type("1\ny\n\n2\n\n\n3\nuninstall\n\n4\n")
    assert program.finish(30) == 0
    assert "Proxy is running!" in program.output
    assert (launch.state / "hosts").read_text() == ORIGINAL_HOSTS


# --- AC-6 and AC-7: the expedition file ---


def test_ac6_several_files_cause_one_question_per_session(launch):
    (launch.state / "app" / "SEASON_DATA_CACHE.JSON").write_text('{"SeasonId": 22}')
    program = launch(installed=False)
    program.wait_for("Select expedition file (1-2): ")
    program.type("x\n")
    program.wait_for("Select expedition file (1-2): ")
    program.type("1\n")
    for _ in range(2):
        program.wait_for("SEASON_DATA_CACHE.JSON (SeasonId=22)")
        program.wait_for("Choice: ")
        program.type("1\n")
        program.wait_for("Expedition: SEASON_DATA_CACHE.JSON (SeasonId=22)")
        program.wait_for("Continue? (y/n): ")
        program.type("n\n")
    program.wait_for("Choice: ")
    program.type("4\n")
    assert program.finish() == 0
    assert program.output.count("Select expedition file") == 2


def test_ac6_a_path_is_the_first_argument(launch, tmp_path):
    other = tmp_path / "other place.txt"
    other.write_text('{"SeasonId": 31}')
    program = launch(other)
    program.wait_for("other place.txt (SeasonId=31)")


def test_ac7_the_menu_shows_the_reason_for_each_refused_file(launch):
    (launch.state / "app" / "bad.json").write_text("<html>")
    (launch.state / "app" / "package.json").write_text("{}")
    program = launch()
    program.wait_for("Choice: ")
    assert "bad.json: not valid JSON" in program.output
    assert "package.json: it has no integer SeasonId" in program.output
    assert "a.JSON (SeasonId=7)" in program.output


def test_ac7_without_a_usable_file_nothing_starts(launch):
    (launch.state / "app" / "a.JSON").write_text("{}")
    program = launch()
    program.wait_for("Choice: ")
    program.type("2\n")
    program.wait_for("No usable expedition JSON file found!")
    program.wait_for("no integer SeasonId")
    program.wait_for(PAUSE)
    assert not program.is_listening() and not program.trusted


def test_ac7_the_menu_shows_at_most_five_refused_files(launch):
    for number in range(8):
        (launch.state / "app" / f"bad{number}.json").write_text("{}")
    program = launch()
    program.wait_for("Choice: ")
    assert program.output.count("Not used:") == 5
    assert "and 3 more" in program.output


# --- AC-8 and AC-17: a failed start ---


def test_ac8_ac17_without_dns_the_start_stops_and_changes_nothing(launch):
    before = (launch.state / "hosts").read_bytes() if launch.state else b""
    program = launch(dns_fails=True)
    installed = (launch.state / "hosts").read_bytes()
    assert before != installed  # the redirects of the fixture
    program.wait_for("Choice: ")
    program.type("2\n")
    program.wait_for("ERROR: No address.")
    program.wait_for(PAUSE)
    assert "Proxy is running!" not in program.output
    assert not (program.trusted or program.is_listening() or program.is_listening("crl_port"))
    assert (launch.state / "hosts").read_bytes() == installed


def test_ac17_an_error_of_the_system_shows_no_traceback(launch):
    program = launch(construction_fails=True)
    program.wait_for("Choice: ")
    program.type("2\n")
    program.wait_for("No space left on device")
    program.wait_for(PAUSE)
    program.type("\n4\n")
    assert program.finish() == 0


def test_ac17_a_busy_port_is_named_and_the_next_start_in_the_same_process_works(launch):
    with socket.socket() as other:
        port = free_port()
        other.bind(("127.0.0.1", port))
        other.listen()
        program = launch(port=port)
        program.wait_for("Choice: ")
        program.type("2\n")
        program.wait_for(f"Port {port} is already in use.")
        program.wait_for(PAUSE)
        assert not program.trusted and not program.is_listening("crl_port")
    program.type("\n")
    program.start_proxy()
    assert program.trusted and program.is_listening()


# --- AC-16: every way to stop ---


STOPS = ("SIGINT", "SIGTERM", "SIGHUP")  # names, because Windows has no SIGHUP and still imports this file


def stop_code(name):
    """Return the exit code after this signal. Ctrl+C only stops the proxy, and the menu ends normally."""
    return 0 if name == "SIGINT" else 128 + getattr(signal, name)


@pytest.mark.parametrize("name", STOPS)
def test_ac16_a_signal_removes_the_certificate_and_closes_the_port(launch, name):
    program = launch()
    program.start_proxy()
    with socket.create_connection(("127.0.0.1", program.config["crl_port"])):  # a silent client
        program.process.send_signal(getattr(signal, name))
        program.wait_for("Proxy stopped.", 5)
    if name == "SIGINT":
        program.wait_for(PAUSE)
        assert not program.trusted and not program.is_listening()
        program.type("\n4\n")
    assert program.finish() == stop_code(name)
    assert not program.trusted and not program.is_listening()
    assert REMINDER in program.output


@pytest.mark.parametrize("name", STOPS)
def test_ac16_a_signal_during_the_start_leaves_nothing(launch, name):
    program = launch(dns_delay=5)
    program.wait_for("Choice: ")
    program.type("2\n")
    program.wait_for("DNS-STARTED")
    program.process.send_signal(getattr(signal, name))
    program.wait_for("Proxy stopped.", 3)
    if name == "SIGINT":
        program.type("\n4\n")
    assert program.finish() == stop_code(name)
    assert not (program.trusted or program.is_listening() or program.is_listening("crl_port"))


def test_ac16_many_signals_at_once_do_not_break_the_cleanup(launch):
    program = launch(remove_delay=1)
    program.start_proxy()
    program.process.send_signal(signal.SIGINT)
    program.wait_for("Stopping proxy...")
    for _ in range(20):
        program.process.send_signal(signal.SIGINT)
        time.sleep(0.005)
    program.process.send_signal(signal.SIGTERM)
    assert program.trusted  # all of them came during the removal
    assert program.finish() == 128 + signal.SIGTERM
    assert not program.trusted and not program.is_listening()


def test_ac16_a_closed_terminal_removes_the_certificate(launch):
    program = launch(terminal=True)
    program.start_proxy()
    assert program.trusted
    program.hang_up()
    program.process.wait(10)  # Python can replace the exit code, because it cannot flush the dead terminal
    assert not program.trusted and not program.is_listening()


def test_ac16_ctrl_c_in_a_terminal_stops_the_proxy_and_leaves_the_menu_usable(launch):
    program = launch(terminal=True)
    program.start_proxy()
    program.type("\x03")
    program.wait_for("Proxy stopped.")
    program.wait_for(PAUSE)
    assert not program.trusted
    program.type("\n")
    program.wait_for("Choice: ")
    program.type("\x03")
    assert program.finish() == 0


def test_ac16_a_closed_input_stops_the_proxy(launch):
    program = launch()
    program.start_proxy()
    program.close_input()
    assert program.finish() == 0
    assert not program.trusted


@pytest.mark.parametrize(
    ("answers", "prompt"),
    [
        ([], "Choice: "),
        (["1\n"], "Continue? (y/n): "),
        (["3\n"], "Type 'uninstall' to confirm: "),
        (["2\n", "\n"], PAUSE),
    ],
    ids=["menu", "install", "uninstall", "pause"],
)
@pytest.mark.parametrize("how", ["ctrl-c", "eof"])
def test_ac16_ctrl_c_or_eof_at_a_prompt_shows_no_traceback(launch, answers, prompt, how):
    program = launch()
    program.wait_for("Choice: ") if answers else None
    for answer in answers:
        program.type(answer)
        if answer == "2\n":
            program.wait_for(READY)
    program.wait_for(prompt)
    installed = (launch.state / "hosts").read_bytes()
    if how == "eof":
        program.close_input()
    else:
        program.process.send_signal(signal.SIGINT)
        if answers:
            if answers == ["3\n"]:
                program.wait_for(PAUSE)
                program.type("\n")
            program.wait_for("Choice: ")
            program.type("4\n")
    assert program.finish() == 0
    assert (launch.state / "hosts").read_bytes() == installed


def test_ac16_a_failed_removal_shows_the_command(launch):
    (launch.state / "removal-fails").touch()
    program = launch()
    program.start_proxy()
    program.type("\n")
    program.wait_for("certutil -delstore Root")
    assert not program.is_listening()


def test_ac16_uninstall_and_the_next_start_remove_a_certificate_that_a_crash_left(launch):
    first = launch()
    first.start_proxy()
    first.process.kill()
    first.process.wait()
    assert first.trusted
    second = launch(dns_fails=True)
    second.wait_for("Choice: ")
    second.type("2\n")
    second.wait_for("ERROR: No address.")
    assert not second.trusted
    (launch.state / "trusted.der").touch()
    second.wait_for(PAUSE)
    second.type("\n3\nuninstall\n")
    second.wait_for("Hosts file restored successfully.")
    assert not second.trusted
    (launch.state / "trusted.der").touch()
    second.wait_for(PAUSE)
    second.type("\n3\n")
    second.wait_for("Not currently installed.")
    assert not second.trusted


def test_ac16_an_installation_keeps_the_certificate_of_another_running_copy(launch):
    first = launch()
    first.start_proxy()
    second = launch()
    second.wait_for("Choice: ")
    second.type("1\ny\n")
    second.wait_for("Already installed.")
    assert first.trusted and first.is_listening()


# --- AC-18: the self-test ---


def test_ac18_a_good_self_test_invites_the_user(launch, upstream):
    upstream.answers["/season"] = reply(b"real")
    program = launch()
    program.start_proxy()
    assert "Self-test passed" in program.output and "enjoy your expedition" in program.output
    assert "WARNING" not in program.output
    assert upstream.connections == 5  # one request for /season and one check of each server


def test_ac18_a_failed_self_test_does_not_invite_the_user(launch):
    program = launch(redirected=False)
    program.start_proxy()
    assert "PROBLEM: DNS: merged-nms-auth.nomanssky.com resolves to 192.0.2.1" in program.output
    assert "Proxy is running!" in program.output
    assert "The self-test FAILED" in program.output and "enjoy your expedition" not in program.output


def test_ac18_an_upstream_failure_is_a_separate_warning(launch, upstream):
    upstream.close()
    program = launch()
    program.start_proxy()
    assert "WARNING: The real servers do not answer" in program.output
    assert "try again later" in program.output and "PROBLEM" not in program.output
    assert "enjoy your expedition" not in program.output


# --- AC-2 to AC-4 in the menu, and AC-19 ---


def test_ac3_a_damaged_block_is_named_by_the_menu_and_by_uninstall(launch):
    program = launch()
    damaged = (launch.state / "hosts").read_text().replace("# NMS-EXPEDITIONS-ONLINE-END\n", "")
    program.wait_for("Choice: ")
    (launch.state / "hosts").write_text(damaged)
    program.type("9\n")
    program.wait_for("DAMAGED, select 1")
    program.wait_for("Choice: ")
    program.type("3\nuninstall\n")
    program.wait_for("END marker is missing")
    assert "restored successfully" not in program.output
    program.wait_for(PAUSE)
    (launch.state / "hosts").write_text("# NMS-EXPEDITIONS-ONLINE-START\n")
    program.type("\n3\n")
    program.wait_for("END marker is missing")
    assert "Not currently installed" not in program.output


@pytest.mark.parametrize("answers", ["2\n", "1\ny\n"], ids=["run", "install"])
def test_ac2_run_and_install_make_an_old_hosts_file_readable(launch, answers):
    program = launch()
    (launch.state / "hosts").chmod(0o600)
    program.wait_for("Choice: ")
    program.type(answers)
    program.wait_for(READY if answers == "2\n" else "Already installed.")
    assert (launch.state / "hosts").stat().st_mode & 0o777 == 0o644


@pytest.mark.parametrize("installed", [True, False])
def test_ac19_the_exit_reminds_of_the_redirects_only_when_they_remain(launch, installed):
    program = launch(installed=installed)
    program.wait_for("Choice: ")
    program.type("4\n")
    assert program.finish() == 0
    assert (REMINDER in program.output) == installed


def test_ac9_ac10_the_game_gets_the_expedition_from_the_running_program(launch, upstream):
    """The strict client trusts only what the program put into the trust store."""
    import ssl

    upstream.answers["/Steam"] = reply(b'{"settings":{"seasonData":{"currentSeason":1}}}')
    program = launch()
    program.start_proxy()

    class Proxy:
        port = program.config["port"]

        @staticmethod
        def client_context():
            context = ssl.create_default_context()
            context.load_verify_locations(cadata=(launch.state / "trusted.der").read_bytes())
            context.verify_flags |= ssl.VERIFY_X509_STRICT
            return context

    with GameClient(Proxy, STATIC) as client:
        assert client.ask(request("GET", "/season", STATIC))[2] == b'{"SeasonId":7}'
    with GameClient(Proxy, AUTH) as client:
        assert b'"currentSeason":7' in client.ask(request("POST", "/Steam", AUTH, "Content-Length: 0"), "POST")[2]
