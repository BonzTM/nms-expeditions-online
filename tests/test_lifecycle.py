"""Start and stop of the proxy object. The criteria are in specs/0001-release-1-1-3.md."""

import http.client
import socket
import ssl
import threading
import time

import pytest

from nms_expeditions_online.dns_resolve import ResolveError
from nms_expeditions_online.expedition import load_expedition
from nms_expeditions_online.game_hosts import NMS_HOSTNAMES
from nms_expeditions_online.listeners import MAX_CONNECTIONS
from nms_expeditions_online.proxy_server import ProxyServer, StartError
from nms_expeditions_online.self_test import run_self_test
from tests.fake_upstream import STATIC, Stall
from tests.wire import GameClient, request


class RecordingTrustStore:
    """A trust store with state. The hooks run inside the calls."""

    def __init__(self):
        self.trusted = []
        self.calls = []
        self.on_install = lambda: None
        self.on_remove = lambda: None
        self.problem = None

    def install(self, certificate):
        self.calls.append("install")
        self.trusted.append(certificate)
        return self.on_install()

    def remove(self):
        self.calls.append("remove")
        self.on_remove()
        if self.problem is None:
            self.trusted.clear()
        return self.problem


@pytest.fixture
def store():
    return RecordingTrustStore()


@pytest.fixture
def make(upstream, expedition_path, store):
    servers = []

    def build(**options):
        defaults = dict(
            port=0,
            crl_port=0,
            resolve=lambda: dict.fromkeys(NMS_HOSTNAMES, "127.0.0.1"),
            upstream_port=upstream.port,
            upstream_context=ssl.create_default_context(cafile=upstream.ca_path),
            trust_store=store,
        )
        servers.append(ProxyServer(load_expedition(expedition_path), **defaults | options))
        servers[-1].client_context = lambda s=servers[-1]: ssl.create_default_context(cadata=s.authority.pem())
        return servers[-1]

    yield build
    for server in servers:
        server.stop()


def is_listening(port, address="127.0.0.1"):
    with socket.socket() as sock:
        sock.settimeout(1)
        return sock.connect_ex((address, port)) == 0


def crl_port(proxy):
    return proxy._servers[1].port


def test_ac16_stop_removes_the_certificate_before_it_closes_the_port(make, store):
    proxy = make()
    proxy.start()
    listening = []
    store.on_remove = lambda: listening.append(is_listening(proxy.port))
    assert store.trusted == [proxy.authority.certificate]
    assert proxy.stop() is None
    assert (listening, store.trusted) == ([True], [])
    assert not is_listening(proxy.port) and not is_listening(crl_port(proxy))


def test_ac16_stop_is_quick_with_silent_clients_and_ends_their_connections(make, upstream):
    upstream.answers["/x"] = Stall()
    proxy = make()
    proxy.start()
    with (
        socket.create_connection(("127.0.0.1", crl_port(proxy)), timeout=5) as silent_crl,
        socket.create_connection(("127.0.0.1", proxy.port), timeout=5) as silent_game,
        GameClient(proxy, STATIC, timeout=5) as idle,
        GameClient(proxy, STATIC, timeout=5) as waiting,
    ):
        waiting.send(request("GET", "/x", STATIC))
        _wait_until(lambda: upstream.requests)
        start = time.monotonic()
        proxy.stop()
        assert time.monotonic() - start < 2
        assert [silent_crl.recv(1), silent_game.recv(1), idle.read_to_end()] == [b"", b"", b""]
        waiting.read_to_end()
        assert time.monotonic() - start < 3


def test_ac16_stop_twice_and_from_two_threads(make, store):
    proxy = make()
    proxy.start()
    store.on_remove = lambda: time.sleep(0.2)
    threads = [threading.Thread(target=proxy.stop) for _ in range(2)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join(5)
    assert proxy.stop() is None
    assert store.calls == ["remove", "install", "remove"]
    assert store.trusted == []


def test_ac16_a_failed_removal_is_reported_and_the_next_stop_tries_again(make, store):
    proxy = make()
    proxy.start()
    store.problem = "still trusted"
    assert proxy.stop() == "still trusted"
    assert not is_listening(proxy.port)
    store.problem = None
    assert proxy.stop() is None
    assert store.trusted == []


def test_ac16_ctrl_c_during_the_installation_of_the_certificate_removes_it(make, store):
    def interrupt():
        raise KeyboardInterrupt

    store.on_install = interrupt
    proxy = make()
    with pytest.raises(KeyboardInterrupt):
        proxy.start()
    assert store.calls == ["remove", "install", "remove"]
    assert store.trusted == [] and not is_listening(proxy.port)


def test_ac16_a_stop_during_the_start_wins(make, store):
    """The console handler of Windows stops from its own thread while the main thread still starts."""
    waiting, go_on = threading.Event(), threading.Event()

    def resolve():
        waiting.set()
        go_on.wait(5)
        return dict.fromkeys(NMS_HOSTNAMES, "127.0.0.1")

    proxy = make(resolve=resolve)
    errors = []

    def start():
        try:
            proxy.start()
        except StartError as error:
            errors.append(error)

    thread = threading.Thread(target=start)
    thread.start()
    assert waiting.wait(5)
    proxy.stop()
    go_on.set()
    thread.join(5)
    assert len(errors) == 1
    assert "install" not in store.calls and store.trusted == []


def test_ac16_the_start_removes_an_old_certificate_first(make, store):
    store.trusted.append(b"old")
    proxy = make()
    proxy.start()
    assert store.trusted == [proxy.authority.certificate]


def test_ac17_a_busy_port_leaves_nothing_and_does_not_touch_the_trust_store(make, store):
    running = make()
    running.start()
    calls = list(store.calls)
    with pytest.raises(StartError, match=f"Port {running.port} is already in use"):
        make(port=running.port).start()
    assert store.calls == calls and store.trusted == [running.authority.certificate]
    running.stop()
    again = make(port=running.port)
    again.start()
    assert is_listening(again.port)


def test_ac17_a_busy_revocation_port_releases_the_game_port(make, store):
    with socket.create_server(("127.0.0.1", 0)) as other:
        proxy = make(crl_port=other.getsockname()[1])
        with pytest.raises(StartError, match="already in use"):
            proxy.start()
    assert store.calls == [] and not is_listening(proxy.port)


def test_ac17_a_failed_resolution_or_certificate_leaves_nothing(make, store, monkeypatch, tmp_path):
    files = tmp_path / "temporary"
    files.mkdir()
    monkeypatch.setattr("tempfile.tempdir", str(files))

    def fail(*_):
        raise ResolveError("no answer")

    proxy = make(resolve=fail)
    with pytest.raises(StartError, match="no answer"):
        proxy.start()
    assert "install" not in store.calls and not is_listening(proxy.port) and not is_listening(crl_port(proxy))
    make().start()
    assert list(files.iterdir()) == []


def test_ac17_a_refused_installation_is_a_warning_and_the_stop_still_removes(make, store, capsys):
    store.on_install = lambda: "access denied"
    proxy = make()
    proxy.start()
    assert "WARNING: Failed to install the proxy CA certificate: access denied" in capsys.readouterr().out
    proxy.stop()
    assert store.trusted == []


@pytest.mark.skipif(not hasattr(socket, "SO_REUSEPORT"), reason="needs the whole 127.0.0.0/8 network, as on Linux")
def test_the_listeners_are_only_on_127_0_0_1(make):
    proxy = make()
    proxy.start()
    for port in (proxy.port, crl_port(proxy)):
        assert is_listening(port)
        assert not is_listening(port, "127.0.0.2")


def test_the_revocation_server_sends_the_list_while_a_silent_client_waits(make):
    proxy = make()
    proxy.start()
    with socket.create_connection(("127.0.0.1", crl_port(proxy))):
        connection = http.client.HTTPConnection("127.0.0.1", crl_port(proxy), timeout=3)
        connection.request("GET", proxy.authority.crl_path)
        response = connection.getresponse()
        assert (response.status, response.read()) == (200, proxy.authority.revocation_list)
        assert response.getheader("Content-Type") == "application/pkix-crl"
        connection.close()


def test_a_connection_over_the_limit_is_closed_and_a_free_place_is_used_again(make, capsys):
    proxy = make()
    proxy.start()
    clients = [socket.create_connection(("127.0.0.1", proxy.port), timeout=5) for _ in range(MAX_CONNECTIONS)]
    with socket.create_connection(("127.0.0.1", proxy.port), timeout=5) as extra:
        assert extra.recv(1) == b""
    assert "Max connections" in capsys.readouterr().out
    for client in clients:
        client.close()
    _wait_until(lambda: proxy._servers[0]._slots._value == MAX_CONNECTIONS)
    with GameClient(proxy, STATIC) as client:
        assert client.ask(request("GET", "/season", STATIC))[0] == 200


@pytest.mark.parametrize("where", ["resolve", "certificates", "install"])
def test_ac17_a_system_error_during_the_start_is_a_start_error_after_the_cleanup(make, store, monkeypatch, where):
    def fail(*_, **__):
        raise OSError(28, "No space left on device")

    options = {"resolve": fail} if where == "resolve" else {}
    if where == "certificates":
        monkeypatch.setattr("tempfile.TemporaryDirectory", fail)
    if where == "install":
        store.on_install = fail
    proxy = make(**options)
    with pytest.raises(StartError, match="No space left on device"):
        proxy.start()
    assert store.trusted == [] and not is_listening(proxy.port)


def test_ac17_a_later_start_waits_for_a_port_that_becomes_free(make):
    other = socket.create_server(("127.0.0.1", 0))
    timer = threading.Timer(0.5, other.close)
    proxy = make(port=other.getsockname()[1])
    timer.start()
    proxy.start(bind_timeout=5)
    assert is_listening(proxy.port)


def test_ac17_the_wait_for_the_port_ends_and_names_the_game(make):
    with socket.create_server(("127.0.0.1", 0)) as other:
        start = time.monotonic()
        with pytest.raises(StartError, match="(?s)already in use.*close the game"):
            make(port=other.getsockname()[1]).start(bind_timeout=0.6)
        assert 0.5 < time.monotonic() - start < 2
        start = time.monotonic()
        with pytest.raises(StartError) as error:
            make(port=other.getsockname()[1]).start()
        assert time.monotonic() - start < 0.4 and "close the game" not in str(error.value)


def test_the_revocation_address_belongs_to_one_run(make):
    """Windows keeps a list by its address until it expires, and each run has another authority."""
    first, second = make(), make()
    first.start()
    second.start()
    assert first.authority.crl_path != second.authority.crl_path
    for path, status in ((first.authority.crl_path, 200), (second.authority.crl_path, 404), ("/crl", 404)):
        connection = http.client.HTTPConnection("127.0.0.1", crl_port(first), timeout=3)
        connection.request("GET", path)
        assert connection.getresponse().status == status
        connection.close()


@pytest.mark.parametrize("case", ["same", "other-expedition", "not-running"])
def test_ac18_the_self_test_compares_the_answer_with_the_chosen_expedition(make, tmp_path, monkeypatch, case):
    # On Windows the self-test asks the real root store, which these tests never change. The exe proves that part.
    monkeypatch.setattr("nms_expeditions_online.self_test.is_windows", lambda: False)
    proxy = make()
    proxy.start()
    if case == "other-expedition":
        other = tmp_path / "other.json"
        other.write_text('{"SeasonId": 8}')
        proxy.expedition = load_expedition(other)
    if case == "not-running":
        proxy.stop()
    result = run_self_test(proxy, lookup=lambda _: {"127.0.0.1"})
    assert len(result.problems) == (0 if case == "same" else 1)
    assert all("/season" in problem for problem in result.problems)


def _wait_until(condition, timeout=5):
    end = time.monotonic() + timeout
    while not condition():
        assert time.monotonic() < end
        time.sleep(0.01)
