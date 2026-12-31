"""What the game and the real servers see on the wire. The criteria are in specs/0001-release-1-1-3.md.

A real TLS client talks to the real proxy, and the proxy talks to a real TLS server with its own CA.
"""

import json
import socket
import ssl
import time

import pytest

from tests.conftest import EXPEDITION
from tests.fake_upstream import AUTH, DISCOVERY, GAME_HOSTS, STATIC, FakeUpstream, Stall, reply
from tests.launcher import RunningProxy
from tests.wire import GameClient, ask, chunked, header, problem_lines, request

LIMIT = 10 * 1024 * 1024


# --- AC-11: forwarding ---


@pytest.mark.parametrize(
    "sent",
    [
        request("GET", "//a/../b?q=%20&x=1", STATIC),
        request(
            "POST",
            "/x",
            STATIC,
            "user-agent: Test/1",
            "X-Zed: 1",
            "x-lower_Name: 2",
            "Accept: */*",
            "X-Zed: again",
            "X-Latin: \xe9",
            "Connection: keep-alive",
            "Content-Length: 5",
            "X-Empty:  ",
            body=b"\x00\r\n\xff0",
        ),
        request("DELETE", "/x\xe9", STATIC),
        request("POST", "/x", STATIC, "Content-Length: 0"),
        request("PUT", "/x", STATIC, "Transfer-Encoding: chunked", "X-After: 1", body=b"3\r\nabc\r\n0\r\n\r\n"),
        request("POST", "/x", STATIC, "Transfer-Encoding: chunked", body=b"0\r\n\r\n"),
    ],
    ids=["target", "headers", "latin-target", "empty", "chunked", "empty-chunked"],
)
def test_ac11_the_real_server_gets_the_same_bytes(proxy, upstream, sent):
    ask(proxy, STATIC, sent, sent.split()[0].decode())
    assert [r.replace(b"X-Empty: \r\n", b"X-Empty:  \r\n") for r in upstream.requests] == [sent]


MULTIPART = b'--b\r\nContent-Disposition: form-data; name="f"; filename="a"\r\n\r\n\x00data\r\n--b--\r\n'
MANY = [f"X-{number}: {number}" for number in range(150)]


@pytest.mark.parametrize(
    "headers",
    [
        ["Content-Type: multipart/form-data; boundary=b"],
        ["Content-Type: multipart/mixed; boundary=b", "MIME-Version: 1.0"],
        ["Content-Type: multipart/form-data"],
        ["Content-Type: message/rfc822"],
        ["Content-Type: message/delivery-status"],
        ["Content-Transfer-Encoding: base64", "Content-Type: multipart/mixed; boundary=b"],
        ["Content-Type: ;;;=", "Subject: =?utf-8?q?a?="],
        ["X-NoSpace:1", "X-Spaces:   a  b  ", "X-Tab:\ta", "X-Colon: a:b", "X-Empty:"],
        ["X-Folded: a\r\n b\r\n\tc"],
        ["X-Utf8: \xc3\x85\xc2\x85", "X-N\xe9: 1", "X-Nul: a\x00\x0b\x0c\x1cb"],
        ["From: a", "Connection: Upgrade, keep-alive", "Upgrade: h2c", "TE: trailers"],
        MANY,
        ["X-Long: " + "a" * 60_000],
    ],
    ids="form mixed no-boundary message status base64 odd spaces folded bytes hop many long".split(),
)
def test_ac11_real_world_headers_reach_the_server_as_the_same_bytes(proxy, upstream, headers):
    sent = request("POST", "/x", STATIC, *headers, f"Content-Length: {len(MULTIPART)}", body=MULTIPART)
    assert ask(proxy, STATIC, sent, "POST")[0] == 404
    assert upstream.requests == [sent]


@pytest.mark.parametrize("method", ["PROPFIND", "M-SEARCH", "get", "X!#$%&'*+.^_`|~1"])
def test_ac11_any_method_is_forwarded(proxy, upstream, method):
    sent = request(method, "/x", STATIC)
    assert ask(proxy, STATIC, sent)[0] == 404
    assert upstream.requests == [sent]


def test_ac11_only_the_ascii_space_splits_the_request_line(proxy, upstream):
    sent = request("GET", "/a\xa0b\x85c", STATIC)
    assert ask(proxy, STATIC, sent)[0] == 404
    assert upstream.requests == [sent]


def test_ac11_one_empty_line_before_a_request_is_skipped(proxy, upstream):
    sent = request("POST", "/x", STATIC, "Content-Length: 1", body=b"a")
    with GameClient(proxy, STATIC) as client:
        client.ask(sent, "POST")
        assert client.ask(b"\r\n" + sent, "POST")[0] == 404
    assert upstream.requests == [sent, sent]


@pytest.mark.parametrize("count", [1, 8])
def test_ac11_informational_answers_are_skipped(proxy, upstream, count):
    hints = b"HTTP/1.1 103 Early Hints\r\nLink: </a>\r\n\r\n" * count
    upstream.answers["/x"] = hints + reply(b"final", "X-Real: yes")
    status, headers, body = ask(proxy, STATIC, request("GET", "/x", STATIC))
    assert (status, header(headers, "X-Real"), header(headers, "Link"), body) == (200, ["yes"], [], b"final")


@pytest.mark.parametrize(
    "first", [b"HTTP/1.1 100 Continue\r\n\r\n" * 9, b"HTTP/1.1 101 Switching Protocols\r\n\r\n"], ids=["nine", "101"]
)
def test_ac12_endless_informational_answers_and_a_protocol_change_give_502(proxy, upstream, capsys, first):
    upstream.answers["/x"] = first + reply(b"final")
    assert ask(proxy, STATIC, request("GET", "/x", STATIC))[0] == 502
    assert len(problem_lines(capsys)) == 1


def test_ac11_the_headers_of_an_answer_arrive_as_the_same_bytes(proxy, upstream):
    lines = [
        *MANY,
        "Set-Cookie: a",
        "Set-Cookie: b",
        "X-NoSpace:1",
        "X-Utf8: \xc3\x85",
        "Content-Type: multipart/mixed",
    ]
    upstream.answers["/x"] = reply(b"body", *lines)
    with GameClient(proxy, STATIC) as client:
        client.send(request("GET", "/x", STATIC, "Connection: close"))
        assert client.read_to_end() == upstream.answers["/x"]


def test_ac11_an_unknown_transfer_coding_of_the_answer_is_not_passed_on_as_plain(proxy, upstream):
    upstream.answers["/x"] = b"HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip, chunked\r\n\r\n1\r\na\r\n0\r\n\r\n"
    assert ask(proxy, STATIC, request("GET", "/x", STATIC))[0] == 502


def test_ac11_connection_close_in_a_list_closes(proxy, upstream):
    with GameClient(proxy, STATIC, timeout=3) as client:
        client.send(request("GET", "/x", STATIC, "Connection: TE, Close"))
        assert client.read_to_end().endswith(b"unknown")


def test_a_keep_alive_answer_does_not_wait_for_a_delayed_acknowledgement(proxy, upstream):
    """Head and body leave in one TLS record and so in one write. The client reads record by record."""
    upstream.answers["/x"] = reply(b"body")
    with GameClient(proxy, STATIC) as client:
        for _ in range(3):
            client.send(request("GET", "/x", STATIC))
            record = client.tls.recv(16384)
            assert record.startswith(b"HTTP/1.1 200") and record.endswith(b"\r\n\r\nbody")


def test_small_writes_are_not_delayed_on_either_side(proxy, upstream):
    upstream.answers["/x"] = Stall()
    with GameClient(proxy, STATIC) as client:
        client.send(request("GET", "/x", STATIC))
        end = time.monotonic() + 5
        while not upstream.requests and time.monotonic() < end:
            time.sleep(0.01)
        sockets = [s for s in proxy.server._servers[0].sockets._sockets if s.fileno() >= 0]
        assert len(sockets) == 2
        assert all(s.getsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY) for s in sockets)


def test_ac11_keep_alive_serves_three_requests(proxy, upstream):
    upstream.answers["/x"] = lambda sent: reply(sent.partition(b"\r\n\r\n")[2])
    with GameClient(proxy, STATIC) as client:
        got = [
            client.ask(request("POST", "/x", STATIC, "Content-Length: 3", body=body), "POST")[2]
            for body in (b"one", b"two", b"six")
        ]
    assert got == [b"one", b"two", b"six"]


def test_ac11_two_requests_in_one_write_get_two_answers(proxy, upstream):
    upstream.answers |= {"/a": reply(b"first"), "/b": reply(b"second")}
    with GameClient(proxy, STATIC) as client:
        client.send(request("POST", "/a", STATIC, "Content-Length: 4", body=b"body") + request("GET", "/b", STATIC))
        assert [client.receive()[2], client.receive()[2]] == [b"first", b"second"]


@pytest.mark.parametrize(
    ("answer", "body"),
    [
        (chunked(b"A\r\n0\r\n\r\nB", b"end"), b"A\r\n0\r\n\r\nBend"),
        (b"HTTP/1.1 200 OK\r\nX-Real: yes\r\n\r\nno length", b"no length"),
        (reply(b"plain"), b"plain"),
        (reply(b"plain", "Transfer-Encoding: identity"), b"plain"),
    ],
    ids=["crlf-0-crlf", "no-length", "length", "identity"],
)
def test_ac11_the_answer_arrives_complete_and_the_connection_stays_usable(proxy, upstream, answer, body):
    upstream.answers["/x"] = answer
    with GameClient(proxy, STATIC, timeout=3) as client:
        for _ in range(2):
            _, headers, got = client.ask(request("GET", "/x", STATIC))
            assert (got, header(headers, "Content-Length")) == (body, [str(len(body))])


def test_ac11_chunked_request_data_with_crlf_0_crlf_arrives_complete(proxy, upstream):
    data = b"A\r\n0\r\n\r\nB"
    body = b"9;ext=1\r\n" + data + b"\r\n1\r\nC\r\n0\r\nX-Trailer: 1\r\n\r\n"
    assert len(data) == 9
    with GameClient(proxy, STATIC) as client:
        client.ask(request("POST", "/x", STATIC, "Transfer-Encoding: chunked", body=body), "POST")
        client.ask(request("GET", "/y", STATIC))
    assert upstream.requests[0].endswith(b"\r\n\r\nA\r\n" + data + b"C\r\n0\r\n\r\n")
    assert len(upstream.requests) == 2


@pytest.mark.parametrize(
    ("method", "answer", "status"),
    [
        ("HEAD", b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\n", 200),
        ("GET", b"HTTP/1.1 204 No Content\r\n\r\n", 204),
        ("GET", b'HTTP/1.1 304 Not Modified\r\nETag: "a"\r\nContent-Length: 5\r\n\r\n', 304),
    ],
)
def test_ac11_answers_without_a_body_do_not_delay_the_next_request(proxy, upstream, method, answer, status):
    upstream.answers |= {"/x": answer, "/next": reply(b"next")}
    with GameClient(proxy, STATIC, timeout=3) as client:
        client.send(request(method, "/x", STATIC))
        head = b""
        while not head.endswith(b"\r\n\r\n"):
            head += client.tls.recv(1)
        assert head.split(b"\r\n")[0].split()[1] == str(status).encode()
        assert head.partition(b"\r\n")[2] == answer.partition(b"\r\n")[2]
        assert client.ask(request("GET", "/next", STATIC))[2] == b"next"


def test_ac11_expect_continue_gets_100_before_the_body_and_reaches_the_server(proxy, upstream):
    upstream.answers["/x"] = reply(b"done")
    head = request("POST", "/x", STATIC, "Expect: 100-continue", "Content-Length: 3")
    with GameClient(proxy, STATIC, timeout=3) as client:
        client.send(head)
        expected = b"HTTP/1.1 100 Continue\r\n\r\n"
        assert client.tls.recv(len(expected)) == expected
        client.send(b"abc")
        assert client.receive("POST")[2] == b"done"
    assert upstream.requests == [head + b"abc"]


def test_ac11_a_too_large_body_is_refused_before_it_is_asked_for(proxy, upstream):
    with GameClient(proxy, STATIC, timeout=3) as client:
        client.send(request("POST", "/x", STATIC, "Expect: 100-continue", f"Content-Length: {LIMIT + 1}"))
        assert client.read_to_end().startswith(b"HTTP/1.1 413")
    assert upstream.requests == []


def test_ac11_connection_close_wins_over_keep_alive_of_the_server(proxy, upstream):
    upstream.answers["/x"] = reply(b"bye", "Connection: keep-alive")
    with GameClient(proxy, STATIC, timeout=3) as client:
        client.send(request("GET", "/x", STATIC, "Connection: close"))
        assert client.read_to_end().endswith(b"\r\n\r\nbye")


@pytest.mark.parametrize(("size", "status"), [(LIMIT, 200), (LIMIT + 1, 413)], ids=["at-the-limit", "over-the-limit"])
def test_ac11_a_request_body_over_10_mib_is_refused(proxy, upstream, size, status):
    upstream.answers["/x"] = reply(b"ok")
    got = ask(proxy, STATIC, request("POST", "/x", STATIC, f"Content-Length: {size}", body=b"a" * size), "POST")
    assert (got[0], len(upstream.requests)) == (status, 1 if status == 200 else 0)


def test_ac11_a_chunked_request_body_over_10_mib_is_refused(proxy, upstream):
    chunk = b"400000\r\n" + b"a" * 0x400000 + b"\r\n"
    sent = request("POST", "/x", STATIC, "Transfer-Encoding: chunked", body=chunk * 3 + b"0\r\n\r\n")
    assert ask(proxy, STATIC, sent, "POST")[0] == 413
    assert upstream.requests == []


def test_ac11_an_answer_over_10_mib_is_refused(proxy, upstream):
    upstream.answers["/x"] = reply(b"a" * (LIMIT + 1))
    assert ask(proxy, STATIC, request("GET", "/x", STATIC))[0] == 502


@pytest.mark.parametrize(
    "sent",
    [
        request("POST", "/x", STATIC, "Content-Length: 1", "Transfer-Encoding: chunked", body=b"0\r\n\r\n"),
        request("POST", "/x", STATIC, "Content-Length: 1", "Content-Length: 2", body=b"ab"),
        request("POST", "/x", STATIC, "Content-Length: -1"),
        request("POST", "/x", STATIC, "Transfer-Encoding: chunked", body=b"-1\r\n"),
        request("POST", "/x", STATIC, "Transfer-Encoding: chunked", body=b"2\r\nabc\r\n0\r\n\r\n"),
        request("GET", "/x", STATIC, "no colon here", "X: 1"),
        request("GET", "/x", STATIC, "Name : value"),
        b"GET /x HTTP/1.1\r\n folded: first\r\n\r\n",
        request("GET", "/x", STATIC, ": no name"),
        request("GET", "/x", STATIC, "X: a\rContent-Length: 9"),
        request("GET", "/x", STATIC, "X: " + "a" * 66_000),
        request("GET", "/x", STATIC, *["X: " + "a" * 1000] * 70),
        request("GET", "/x y", STATIC),
        request("G@T", "/x", STATIC),
        b"GET /x HTTP/2.0\r\n\r\n",
        b"\r\n\r\nGET /x HTTP/1.1\r\n\r\n",
        b"GET /x\r\n\r\n",
    ],
    ids=[
        "two-framings",
        "two-lengths",
        "negative",
        "negative-chunk",
        "long-chunk",
        "bad-header",
        *"space-colon fold no-name cr long many space-target method http-2 two-empty http-0.9".split(),
    ],
)
def test_ac11_an_unclear_request_is_refused_and_not_forwarded(proxy, upstream, capsys, sent):
    with GameClient(proxy, STATIC) as client:
        client.send(sent)
        answer = client.read_to_end()
    assert answer[:12] in (b"HTTP/1.1 400", b"HTTP/1.1 431", b"HTTP/1.1 505")
    assert len(problem_lines(capsys)) == 1
    assert upstream.requests == []


# --- AC-12: failures of the real server ---


@pytest.mark.parametrize(
    "answer",
    [b"", b"nonsense\r\n\r\n", b"HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nshort", chunked(b"abc")[:-7]],
    ids=["closed", "bad", "short", "short-chunked"],
)
def test_ac12_a_failure_gives_502_and_one_line(proxy, upstream, capsys, answer):
    upstream.answers["/x"] = answer
    assert ask(proxy, STATIC, request("GET", "/x", STATIC))[0] == 502
    assert len(problem_lines(capsys)) == 1


def test_ac12_a_server_that_is_down_gives_502_and_one_line(proxy, upstream, capsys):
    upstream.close()
    assert ask(proxy, AUTH, request("POST", "/Steam", AUTH, "Content-Length: 0"), "POST")[0] == 502
    assert len(problem_lines(capsys)) == 1


def test_ac12_a_timeout_gives_504_and_one_line(upstream, expedition_path, capsys):
    upstream.answers["/x"] = Stall(b"HTTP/1.1 200 OK\r\n")
    proxy = RunningProxy(upstream, expedition_path, upstream_timeout=0.5)
    try:
        assert ask(proxy, STATIC, request("GET", "/x", STATIC))[0] == 504
    finally:
        proxy.stop()
    assert len(problem_lines(capsys)) == 1


@pytest.mark.parametrize("case", ["other-name", "unknown-authority"])
def test_ac12_a_wrong_certificate_gives_502_and_the_server_gets_no_request(tmp_path, expedition_path, case):
    names = ["other.nomanssky.com"] if case == "other-name" else GAME_HOSTS
    server = FakeUpstream(tmp_path, names)
    context = None if case == "other-name" else "default of the program"
    proxy = RunningProxy(server, expedition_path, context)
    try:
        assert ask(proxy, DISCOVERY, request("GET", "/x", DISCOVERY))[0] == 502
        assert (server.connections, server.requests) == (1, [])
        assert ask(proxy, STATIC, request("GET", "/season", STATIC))[0] == 200
        assert server.requests == []
    finally:
        proxy.stop()
        server.close()


# --- AC-13: server names ---


@pytest.mark.parametrize("name", [None, "example.com", "nomanssky.com", "x." + STATIC])
def test_ac13_no_or_unknown_server_name_gets_no_answer_and_no_upstream(proxy, upstream, capsys, name):
    context = ssl.create_default_context()
    context.check_hostname, context.verify_mode = False, ssl.CERT_NONE
    data = b""
    with socket.create_connection(("127.0.0.1", proxy.port), timeout=5) as raw:
        try:
            with context.wrap_socket(raw, server_hostname=name) as tls:
                tls.sendall(request("GET", "/season", STATIC))
                data = tls.recv(100)
        except OSError:
            pass
    assert (data, upstream.connections) == (b"", 0)
    lines = problem_lines(capsys)
    assert len(lines) == 1 and lines[0].endswith("closing")
    assert ask(proxy, STATIC, request("GET", "/season", STATIC))[0] == 200  # the control


def test_ac13_the_server_name_selects_the_real_server_without_case(proxy, upstream):
    upstream.answers["/season"] = reply(b"real")
    assert json.loads(ask(proxy, STATIC.upper(), request("GET", "/season", STATIC))[2]) == EXPEDITION


# --- AC-14: console lines ---


def test_ac14_console_lines_have_no_query_and_no_control_characters(proxy, upstream, capsys):
    upstream.answers["/Steam?ticket=SECRET"] = reply(
        b'{"settings":{"seasonData":{"currentSeason":"\\u001b[31m\\nFAKE"}}}'
    )
    ask(proxy, AUTH, request("POST", "/Steam?ticket=SECRET", AUTH, "Content-Length: 0"), "POST")
    ask(proxy, STATIC, request("GET", "/\x9b31m?ticket=SECRET", STATIC))
    with GameClient(proxy, STATIC) as client:
        client.send(b"GET /a b?ticket=SECRET HTTP/1.1\r\n\r\n")
        client.read_to_end()
    output = capsys.readouterr().out
    assert f"POST https://{AUTH}/Steam\n" in output  # the control: the lines are there
    assert "[INTERCEPTED] Auth" in output
    assert "SECRET" not in output
    assert [c for c in output if not c.isprintable() and c != "\n"] == []
    assert not any(line.startswith("FAKE") for line in output.splitlines())
