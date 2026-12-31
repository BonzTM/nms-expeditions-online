"""What the game gets for /season and /Steam. The criteria are in specs/0001-release-1-1-3.md.

A real TLS client talks to the real proxy, and the proxy talks to a real TLS server with its own CA.
"""

import gzip
import json
import time
import zlib

import pytest

from tests.conftest import EXPEDITION
from tests.fake_upstream import AUTH, DISCOVERY, STATIC, Drip, Stall, reply
from tests.wire import GameClient, ask, chunked, header, request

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


def test_ac14_the_warning_does_not_show_a_header_value(proxy, upstream, capsys):
    upstream.answers["/Steam"] = reply(LOGIN, "Content-Encoding: private-marker")
    ask(proxy, AUTH, request("POST", "/Steam", AUTH, "Content-Length: 0"), "POST")
    output = capsys.readouterr().out
    assert "content encoding is not supported" in output  # the control: the warning is there
    assert "private-marker" not in output
