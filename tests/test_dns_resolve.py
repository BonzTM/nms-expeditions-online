"""DNS against real UDP servers on loopback. The criteria are in specs/0001-release-1-1-3.md."""

import socket
import struct
import threading
import time

import pytest

from nms_expeditions_online import dns_resolve
from nms_expeditions_online.dns_resolve import ResolveError, resolve_all
from nms_expeditions_online.game_hosts import NMS_HOSTNAMES

A, CNAME = 1, 5


def question_name(query):
    labels, position = [], 12
    while query[position]:
        labels.append(query[position + 1 : position + 1 + query[position]].decode())
        position += 1 + query[position]
    return ".".join(labels)


def record(kind, data, name=b"\xc0\x0c", family=1):
    return name + struct.pack("!HHIH", kind, family, 60, len(data)) + data


def response(query, *records, query_id=None, question=None, flags=0x8180):
    header = struct.pack("!2sHHHHH", query_id or query[:2], flags, 1, len(records), 0, 0)
    return header + (question or query[12:]) + b"".join(records)


def address(text, **options):
    return record(A, socket.inet_aton(text), **options)


class NameServer:
    """Answers each query with the datagrams that the script returns for it."""

    def __init__(self, script):
        self.script = script
        self.queries = []
        self.socket = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.socket.bind(("127.0.0.1", 0))
        self.address = self.socket.getsockname()
        self.thread = threading.Thread(target=self._serve, daemon=True)
        self.thread.start()

    def _serve(self):
        while True:
            try:
                query, client = self.socket.recvfrom(4096)
            except OSError:
                return
            if query == b"stop":
                return
            self.queries.append(query)
            self.client = client
            for data in self.script(query):
                self.socket.sendto(data, client)

    def close(self):
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
            sock.sendto(b"stop", self.address)
        self.thread.join(5)
        self.socket.close()


@pytest.fixture
def name_server():
    servers = []

    def start(script):
        servers.append(NameServer(script))
        return servers[-1]

    yield start
    for server in servers:
        server.close()


def silent(_query):
    return []


def good(query):
    return [response(query, address("192.0.2.1"))]


def resolve(*servers, query_timeout=0.2, total_timeout=5):
    return resolve_all([s.address for s in servers], query_timeout=query_timeout, total_timeout=total_timeout)


def test_ac8_the_servers_are_google_and_then_cloudflare_on_port_53():
    assert dns_resolve.NAMESERVERS == (("8.8.8.8", 53), ("1.1.1.1", 53))
    assert dns_resolve.TOTAL_TIMEOUT < 15


def test_ac8_the_first_server_is_enough(name_server):
    first, second = name_server(good), name_server(good)
    assert resolve(first, second) == dict.fromkeys(NMS_HOSTNAMES, "192.0.2.1")
    assert [question_name(q) for q in first.queries] == NMS_HOSTNAMES
    assert second.queries == []


@pytest.mark.parametrize(
    "script",
    [
        silent,
        lambda q: [response(q, flags=0x8183)],
        lambda q: [response(q)],
        lambda q: [response(q, address("127.0.0.1"))],
        lambda q: [response(q, record(CNAME, b"\x01a\x00"))],
        lambda q: [response(q, address("192.0.2.9"))[:-1]],
        lambda q: [response(q, address("192.0.2.9"), flags=0x8182)],
        lambda q: [q[:2] + struct.pack("!HHHHH", 0x8180, 1, 65535, 0, 0) + q[12:]],
        lambda q: [response(q, record(A, b"\x01\x02"))],
        lambda q: [response(q, address("192.0.2.9", family=3))],
    ],
    ids="silent nxdomain empty own-address cname-only truncated servfail false-count short-address chaos".split(),
)
def test_ac8_the_second_server_answers_when_the_first_has_no_address(name_server, script):
    first, second = name_server(script), name_server(good)
    assert set(resolve(first, second).values()) == {"192.0.2.1"}
    assert len(first.queries) == len(second.queries) == 4


@pytest.mark.parametrize(
    "wrong",
    [
        lambda q: response(q, address("192.0.2.66"), query_id=bytes([q[0] ^ 1, q[1]])),
        lambda q: response(q, address("192.0.2.66"), question=b"\x04evil\x03com\x00" + q[-4:]),
        lambda q: response(q, address("192.0.2.66"), question=q[12:-4] + struct.pack("!HH", 28, 1)),
        lambda q: response(q, address("192.0.2.66"), flags=0x0100),
        lambda q: b"",
        lambda q: q[:2],
    ],
    ids=["id", "name", "type", "not-a-response", "empty", "short"],
)
def test_ac8_a_wrong_reply_is_ignored_and_the_right_one_after_it_counts(name_server, wrong):
    server = name_server(lambda q: [wrong(q), *good(q)])
    assert set(resolve(server).values()) == {"192.0.2.1"}
    assert len(server.queries) == 4


def test_ac8_a_reply_from_another_source_is_ignored(name_server):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as stranger:
        stranger.bind(("127.0.0.1", 0))

        def script(query):
            stranger.sendto(response(query, address("192.0.2.66")), server.client)
            return good(query)

        server = name_server(script)
        assert set(resolve(server).values()) == {"192.0.2.1"}


def test_ac8_a_cname_before_the_address_is_skipped(name_server):
    alias = record(CNAME, b"\x05alias\x03net\x00")
    server = name_server(lambda q: [response(q, alias, address("192.0.2.1", name=b"\x05alias\x03net\x00"))])
    assert set(resolve(server).values()) == {"192.0.2.1"}


def test_ac8_each_query_has_its_own_id(name_server):
    server = name_server(good)
    resolve(server)
    resolve(server)
    assert len({q[:2] for q in server.queries}) > 2


def test_ac8_a_lost_packet_is_asked_again(name_server):
    server = name_server(lambda q: good(q) if len(server.queries) > 1 else [])
    assert len(resolve(server)) == 4


@pytest.mark.parametrize("script", [silent, lambda q: [b"wrong"] * 50], ids=["silent", "flood"])
def test_ac8_without_an_answer_it_stops_in_time_with_a_clear_message(name_server, script):
    first, second = name_server(script), name_server(script)
    start = time.monotonic()
    with pytest.raises(ResolveError, match=r"merged-nms-auth(.|\n)*DNS servers(.|\n)*firewall"):
        resolve(first, second, query_timeout=0.2, total_timeout=0.5)
    assert time.monotonic() - start < 1.5
    assert first.queries and second.queries


def test_ac8_the_limits_of_the_program_stop_within_15_seconds():
    """The worst case is the total timeout. No query starts after it, and none gets more than the rest."""
    asked = []
    clock = [100.0]

    def query(_hostname, server, timeout):
        asked.append(server[0])
        clock[0] += timeout
        return "192.0.2.1" if server[0] == "1.1.1.1" and len(asked) < 6 else None

    with pytest.MonkeyPatch.context() as patch:
        patch.setattr(dns_resolve, "query_server", query)
        patch.setattr(dns_resolve.time, "monotonic", lambda: clock[0])
        with pytest.raises(ResolveError):
            resolve_all()
    assert clock[0] - 100 <= 15
    assert asked[:2] == ["8.8.8.8", "1.1.1.1"]
