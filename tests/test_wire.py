"""What the game and the real servers see on the wire. The criteria are in specs/0001-release-1-1-3.md.

A real TLS client talks to the real proxy, and the proxy talks to a real TLS server with its own CA.
"""

import gzip
import json
import socket
import ssl
import time
import zlib

import pytest

from tests.conftest import EXPEDITION
from tests.fake_upstream import AUTH, DISCOVERY, GAME_HOSTS, STATIC, Drip, FakeUpstream, Stall, reply
from tests.launcher import RunningProxy
from tests.wire import GameClient, header, request

LOGIN = (
    b'{"zeta":1,"token":"t","id":76561198000000001234,"settings":{"seasonData":{"currentSeason":1,"Hash":2,'
    b'"StartDate":3,"EndDate":4,"nextSeason":5,"nextStartDate":6,"other":9007199254740993}},"alpha":2}'
)
PATCHED_LOGIN = (
    b'{"zeta":1,"token":"t","id":76561198000000001234,"settings":{"seasonData":{"currentSeason":7,'
    b'"Hash":9007199254740995,"StartDate":1000,"EndDate":2000,"nextSeason":0,"nextStartDate":0,'
    b'"other":9007199254740993}},"alpha":2}'
)
LIMIT = 10 * 1024 * 1024


def chunked(*chunks, headers=()):
    head = "\r\n".join(["HTTP/1.1 200 OK", *headers, "Transfer-Encoding: chunked"]).encode()
    return head + b"\r\n\r\n" + b"".join(b"%x\r\n%s\r\n" % (len(c), c) for c in chunks) + b"0\r\n\r\n"


def ask(proxy, host, data, method="GET"):
    with GameClient(proxy, host) as client:
        return client.ask(data, method)


def raw_deflate(data):
    compressor = zlib.compressobj(wbits=-zlib.MAX_WBITS)
    return compressor.compress(data) + compressor.flush()


# --- AC-9: /season ---


@pytest.mark.parametrize("target", ["/season", "/season?platform=steam"])
def test_ac9_season_replaces_the_real_answer_and_keeps_its_other_headers(proxy, upstream, target):
    upstream.answers[target] = reply(
        gzip.compress(b"{}"), "X-Real: yes", "ETag: abc", "Content-Encoding: gzip", status="403 Forbidden"
    )
    status, headers, body = ask(proxy, STATIC, request("GET", target, STATIC))
    assert (status, json.loads(body)) == (200, EXPEDITION)
    assert (header(headers, "X-Real"), header(headers, "ETag")) == (["yes"], ["abc"])
    assert header(headers, "Content-Encoding") == []
    assert header(headers, "Content-Length") == [str(len(body))]


def test_ac9_season_replaces_a_chunked_answer(proxy, upstream):
    upstream.answers["/season"] = chunked(b"old", headers=["Content-Type: text/x-real"])
    _, headers, body = ask(proxy, STATIC, request("GET", "/season", STATIC))
    assert json.loads(body) == EXPEDITION
    assert header(headers, "Transfer-Encoding") == []
    assert header(headers, "Content-Type") == ["text/x-real"]


@pytest.mark.parametrize(
    "answer",
    [Stall(), Drip(b"HTTP/1.1 200 OK\r\n\r\n"), b"", b"nonsense\r\n\r\n"],
    ids=["silent", "slow", "closed", "bad"],
)
def test_ac9_season_answers_alone_within_7_seconds_when_the_real_server_fails(proxy, upstream, answer):
    upstream.answers["/season"] = answer
    start = time.monotonic()
    status, headers, body = ask(proxy, STATIC, request("GET", "/season", STATIC))
    assert (status, json.loads(body)) == (200, EXPEDITION)
    assert header(headers, "Content-Type") == ["application/json; charset=utf-8"]
    assert time.monotonic() - start < 7


def test_ac9_season_answers_when_the_real_server_is_down(proxy, upstream):
    upstream.close()
    status, _, body = ask(proxy, STATIC, request("GET", "/season", STATIC))
    assert (status, json.loads(body)) == (200, EXPEDITION)


@pytest.mark.parametrize(
    ("host", "target"), [(STATIC, "/seasons"), (STATIC, "/x/season"), (STATIC, "/Season"), (DISCOVERY, "/season")]
)
def test_ac9_other_paths_and_hosts_keep_the_real_answer(proxy, upstream, host, target):
    upstream.answers[target] = reply(b"real")
    assert ask(proxy, host, request("GET", target, host))[2] == b"real"


def test_ac9_head_for_season_has_the_length_and_no_body(proxy, upstream):
    upstream.answers["/season"] = reply()
    with GameClient(proxy, STATIC) as client:
        _, headers, _ = client.ask(request("HEAD", "/season", STATIC), "HEAD")
        assert int(header(headers, "Content-Length")[0]) > 50
        upstream.answers["/next"] = reply(b"next")
        assert client.ask(request("GET", "/next", STATIC))[2] == b"next"


# --- AC-10: /Steam ---


@pytest.mark.parametrize(
    "answer",
    [
        reply(LOGIN, "X-Real: yes"),
        chunked(LOGIN[:50], LOGIN[50:], headers=["X-Real: yes"]),
        reply(gzip.compress(LOGIN), "X-Real: yes", "Content-Encoding: gzip"),
        reply(gzip.compress(LOGIN[:9]) + gzip.compress(LOGIN[9:]), "X-Real: yes", "Content-Encoding: GZip"),
        chunked(gzip.compress(LOGIN), headers=["X-Real: yes", "Content-Encoding: gzip"]),
        reply(zlib.compress(LOGIN), "X-Real: yes", "Content-Encoding: deflate"),
        reply(raw_deflate(LOGIN), "X-Real: yes", "Content-Encoding: deflate"),
    ],
    ids=["plain", "chunked", "gzip", "gzip-members", "chunked-gzip", "deflate", "raw-deflate"],
)
def test_ac10_login_is_patched_with_exact_integers_and_order(proxy, upstream, answer):
    upstream.answers["/Steam?a=1"] = answer
    status, headers, body = ask(
        proxy, AUTH, request("POST", "/Steam?a=1", AUTH, "Content-Length: 2", body=b"{}"), "POST"
    )
    assert (status, body) == (200, PATCHED_LOGIN)
    assert header(headers, "X-Real") == ["yes"]
    assert header(headers, "Content-Encoding") == []


@pytest.mark.parametrize(
    ("body", "encoding", "status"),
    [
        (b"not json", None, "200 OK"),
        (b'{"settings":{}}', None, "200 OK"),
        (b"[1]", None, "200 OK"),
        (b'{"error":1}', None, "401 Unauthorized"),
        (LOGIN, "br", "200 OK"),
        (gzip.compress(LOGIN)[:-9], "gzip", "200 OK"),
        (b"damaged", "gzip", "200 OK"),
        (gzip.compress(LOGIN + b" " * LIMIT), "gzip", "200 OK"),
    ],
    ids=["no-json", "no-season", "list", "error", "brotli", "truncated", "damaged", "bomb"],
)
def test_ac10_login_that_cannot_be_patched_stays_original_with_a_warning(
    proxy, upstream, capsys, body, encoding, status
):
    headers = [f"Content-Encoding: {encoding}"] if encoding else []
    upstream.answers["/Steam"] = reply(body, *headers, status=status)
    got = ask(proxy, AUTH, request("POST", "/Steam", AUTH, "Content-Length: 0"), "POST")
    assert (got[0], got[2]) == (int(status[:3]), body)
    assert header(got[1], "Content-Encoding") == ([encoding] if encoding else [])
    assert capsys.readouterr().out.count("[WARN]") == 1


def test_ac10_login_request_is_not_changed(proxy, upstream):
    upstream.answers["/Steam"] = reply(gzip.compress(LOGIN), "Content-Encoding: gzip")
    sent = request("POST", "/Steam", AUTH, "Accept-Encoding: gzip, br", "Content-Length: 2", body=b"{}")
    ask(proxy, AUTH, sent, "POST")
    assert upstream.requests == [sent]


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
    ],
    ids=["crlf-0-crlf", "no-length", "length"],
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
        b"GET /x\r\n\r\n",
    ],
    ids=["two-framings", "two-lengths", "negative", "negative-chunk", "long-chunk", "bad-header", "http-0.9"],
)
def test_ac11_an_unclear_request_is_refused_and_not_forwarded(proxy, upstream, sent):
    with GameClient(proxy, STATIC) as client:
        client.send(sent)
        assert b"400" in client.read_to_end()
    assert upstream.requests == []


# --- AC-12: failures of the real server ---


def _error_lines(capsys):
    return [line for line in capsys.readouterr().out.splitlines() if "[ERROR]" in line or "[WARN]" in line]


@pytest.mark.parametrize(
    "answer",
    [b"", b"nonsense\r\n\r\n", b"HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nshort", chunked(b"abc")[:-7]],
    ids=["closed", "bad", "short", "short-chunked"],
)
def test_ac12_a_failure_gives_502_and_one_line(proxy, upstream, capsys, answer):
    upstream.answers["/x"] = answer
    assert ask(proxy, STATIC, request("GET", "/x", STATIC))[0] == 502
    assert len(_error_lines(capsys)) == 1


def test_ac12_a_server_that_is_down_gives_502_and_one_line(proxy, upstream, capsys):
    upstream.close()
    assert ask(proxy, AUTH, request("POST", "/Steam", AUTH, "Content-Length: 0"), "POST")[0] == 502
    assert len(_error_lines(capsys)) == 1


def test_ac12_a_timeout_gives_504_and_one_line(upstream, expedition_path, capsys):
    upstream.answers["/x"] = Stall(b"HTTP/1.1 200 OK\r\n")
    proxy = RunningProxy(upstream, expedition_path, upstream_timeout=0.5)
    try:
        assert ask(proxy, STATIC, request("GET", "/x", STATIC))[0] == 504
    finally:
        proxy.stop()
    assert len(_error_lines(capsys)) == 1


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
    lines = _error_lines(capsys)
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
