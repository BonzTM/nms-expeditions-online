"""AC-8 to AC-14: DNS and the traffic."""

import gzip
import json
import re
import time

from fakes import AUTH, DISCOVERY, OPAQUE_ANSWER, REPORT, STATIC, expected_auth
from lab import (
    BLOCK,
    EXPEDITION,
    HOSTS_FILE,
    HOSTS_TEXT,
    Lab,
    port_is_open,
    request,
)
from menu import end_of, visible
from report import check, require

PROBLEM = re.compile(r"(?i)error|warn|fail|timed.?out|timeout|refus|certificate|unavailable|(?<![.\d])50[24](?![.\dZ])")
LIMIT = 10 * 1024 * 1024


def _fields(head: str) -> list[tuple[str, str]]:
    return [(line.partition(":")[0], line.partition(":")[2].strip()) for line in head.split("\r\n")[1:]]


def _header(answer: dict, name: str) -> str | None:
    return next((value for key, value in answer["headers"] if key.lower() == name.lower()), None)


# DNS


@check("dns-first", "AC-8 the second DNS server answers when the first is silent")
def _first_dns_silent(lab: Lab) -> None:
    lab.first_dns.behavior = "silent"
    lab.start_proxy()
    lab.note("queries", {"first": lab.first_dns.queries, "second": lab.second_dns.queries})
    require(STATIC in lab.first_dns.queries, "the program did not ask 8.8.8.8 first")
    require(STATIC in lab.second_dns.queries, "the program did not ask 1.1.1.1")
    answer = lab.ask(STATIC, request("GET", "/echo", STATIC))
    require(answer["body"] == "len=0", f"the game server did not answer: {answer}")


@check("dns-silent", "AC-8 the start stops in 15 seconds when no DNS server answers")
def _no_dns(lab: Lab) -> None:
    lab.write_hosts(HOSTS_TEXT + BLOCK)
    lab.first_dns.behavior = lab.second_dns.behavior = "silent"
    program = lab.start()
    start = time.monotonic()
    running, text = program.choose_run()
    seconds = time.monotonic() - start
    lab.note("seconds", seconds)
    require(not running, f"the proxy runs without an address after {seconds:.0f} s")
    require(seconds <= 15, f"the start took {seconds:.1f} s")
    require("DNS" in text, f"the message does not name DNS: {end_of(text)!r}")
    require(not port_is_open() and not program.listeners(), "a listener is left")
    require(HOSTS_FILE.read_bytes() == HOSTS_TEXT + BLOCK, "the hosts file changed")


def _add_false_answer(behavior: str, title: str) -> None:
    @check("dns-false", f"AC-8 a DNS answer with {title} is ignored")
    def _run(lab: Lab) -> None:
        lab.first_dns.behavior = lab.second_dns.behavior = behavior
        lab.start_proxy()
        require(STATIC in lab.first_dns.queries, "the program did not ask, so this proves nothing")
        before = lab.upstream.decoy_connections
        result = lab.talk(STATIC, {"send": request("GET", "/echo", STATIC)}, {"response": "GET"})
        require(lab.upstream.decoy_connections == before, "the program connected to the false address")
        require(result["steps"] and result["steps"][0]["body"] == "len=0", f"no answer: {result['error']}")


_add_false_answer("wrong-id", "a wrong ID")
_add_false_answer("wrong-source", "a wrong source")
_add_false_answer("wrong-question", "a wrong question")


# /season


def _require_season(answer: dict) -> None:
    require(answer["status"] == 200, f"the status is {answer['status']}")
    require(json.loads(answer["body"].encode("latin-1")) == EXPEDITION, f"the body is {answer['body'][:200]!r}")
    require("json" in (_header(answer, "Content-Type") or ""), f"the type is {_header(answer, 'Content-Type')}")


@check("wire", "AC-9 /season with the server up keeps its other headers")
def _season_up(lab: Lab) -> None:
    lab.running_proxy()
    answer = lab.ask(STATIC, request("GET", "/season", STATIC))
    _require_season(answer)
    require(_header(answer, "Request-Id") == "abc", "the header Request-Id is lost")
    require(_header(answer, "X-Odd_Name") == "1", "the header X-Odd_Name is lost")


@check("wire", "AC-9 /season with an error 403 from the server")
def _season_refused(lab: Lab) -> None:
    lab.running_proxy()
    lab.upstream.behavior = "refuse"
    control = lab.ask(STATIC, request("GET", "/echo", STATIC))
    require(control["status"] == 403, f"the control got {control['status']}")
    answer = lab.ask(STATIC, request("GET", "/season", STATIC))
    require(answer["status"] == 200, f"the status is {answer['status']}")
    require(json.loads(answer["body"].encode("latin-1")) == EXPEDITION, "the body is not the expedition")


@check("slow-season", "AC-9 /season with a server that never answers")
def _season_slow(lab: Lab) -> None:
    lab.running_proxy()
    lab.upstream.behavior = "stall"
    _require_season(lab.ask(STATIC, request("GET", "/season", STATIC), timeout=45))


@check("down", "AC-9 the start and /season work with the server down")
def _season_down(lab: Lab) -> None:
    lab.upstream.down()
    try:
        lab.start_proxy()
        _require_season(lab.ask(STATIC, request("GET", "/season", STATIC)))
    finally:
        lab.upstream.up()


# /Steam


def _add_auth(mode: str) -> None:
    @check("wire", f"AC-10 /Steam is patched for a {mode} answer")
    def _run(lab: Lab) -> None:
        lab.running_proxy()
        headers = ("Accept-Encoding: gzip, deflate", f"X-Mode: {mode}", "Content-Length: 2")
        answer = lab.ask(AUTH, request("POST", "/Steam", AUTH, *headers, body="{}"), "POST")
        require(answer["status"] == 200, f"the status is {answer['status']}")
        body = _decoded(answer)
        require(json.loads(body) == expected_auth(EXPEDITION), f"the answer is {body[:400]!r}")
        require(_header(answer, "Request-Id") == "abc", "the header Request-Id is lost")


def _decoded(answer: dict) -> bytes:
    body = answer["body"].encode("latin-1")
    encoding = _header(answer, "Content-Encoding")
    if encoding == "gzip":
        return gzip.decompress(body)
    require(encoding in (None, "identity"), f"the encoding is {encoding}")
    return body


for _mode in ("plain", "chunked", "gzip"):
    _add_auth(_mode)


def _add_auth_original(mode: str, title: str, original: bytes) -> None:
    @check("wire", f"AC-10 /Steam passes {title} on unchanged, with a warning")
    def _run(lab: Lab) -> None:
        program = lab.running_proxy()
        position = program.position()
        headers = (f"X-Mode: {mode}", "Content-Length: 2")
        answer = lab.ask(AUTH, request("POST", "/Steam", AUTH, *headers, body="{}"), "POST")
        require(answer["body"].encode("latin-1") == original, f"the body is {answer['body'][:80]!r}")
        time.sleep(0.3)
        lab.note("console", program.since(position))
        require(PROBLEM.search(visible(program.since(position))), "no warning on the console")


_add_auth_original("opaque", "an unknown encoding", OPAQUE_ANSWER)
_add_auth_original("text", "a text", b"maintenance")


# Requests and answers


def _forward(lab: Lab) -> tuple[list[tuple[str, str]], str, str]:
    """Send one request with unusual headers. Return what arrived at the game server."""
    lab.running_proxy()
    sent = ("user-agent: x", "X-Zed: 1", "x-lower_Name: 2", "Accept: */*", "Content-Length: 4")
    with lab.requests_seen() as seen:
        lab.ask(STATIC, request("PUT", "/a%20b?c=%C3%A9&d", STATIC, *sent, body="\x00\xff\r\n"), "PUT")
    require(len(seen) == 1, f"the game server got {len(seen)} requests")
    return [("Host", STATIC), *((line.split(": ")[0], line.split(": ")[1]) for line in sent)], *seen[0]


@check("wire", "AC-11 a request keeps its method, path, header names and body")
def _forward_content(lab: Lab) -> None:
    sent, head, body = _forward(lab)
    line = head.split("\r\n")[0]
    require(line == "PUT /a%20b?c=%C3%A9&d HTTP/1.1", f"the request line is {line!r}")
    require(body == "\x00\xff\r\n", f"the body is {body!r}")
    names = sorted((key.lower(), value) for key, value in _fields(head))
    require(names == sorted((key.lower(), value) for key, value in sent), f"the headers are {names}")


@check("wire", "AC-11 a request keeps the case and the order of its headers")
def _forward_order(lab: Lab) -> None:
    sent, head, _ = _forward(lab)
    seen = _fields(head)
    require(seen == sent, f"sent {[key for key, _ in sent]}, the server saw {[key for key, _ in seen]}")


@check("wire", "AC-11 a request without a user agent gets no new header")
def _forward_minimal(lab: Lab) -> None:
    lab.running_proxy()
    with lab.requests_seen() as seen:
        lab.ask(STATIC, request("GET", "/dump", STATIC))
    require(len(seen) == 1, f"the game server got {len(seen)} requests")
    require([key.lower() for key, _ in _fields(seen[0][0])] == ["host"], f"the headers are {_fields(seen[0][0])}")


@check("wire", "AC-11 three requests use one connection")
def _keep_alive(lab: Lab) -> None:
    lab.running_proxy()
    step = [{"send": request("POST", "/echo", STATIC, "Content-Length: 3", body="abc")}, {"response": "POST"}]
    result = lab.talk(STATIC, *step, *step, *step)
    bodies = [answer["body"] for answer in result["steps"]]
    require(bodies == ["len=3"] * 3, f"the answers are {bodies}, {result['error']}")


@check("wire", "AC-11 two requests in one write get two answers in order")
def _pipelined(lab: Lab) -> None:
    lab.running_proxy()
    two = request("POST", "/echo", STATIC, "Content-Length: 3", body="abc") + request("GET", "/size", STATIC)
    result = lab.talk(STATIC, {"send": two}, {"response": "POST"}, {"response": "GET"}, timeout=5)
    bodies = [answer["body"] for answer in result["steps"]]
    require(bodies == ["len=3", "12345"], f"the answers are {bodies}, {result['error']}")


@check("wire", "AC-11 a chunked request arrives complete")
def _chunked_request(lab: Lab) -> None:
    lab.running_proxy()
    body = "3\r\nabc\r\n9\r\nA\r\n0\r\n\r\nB\r\n0\r\n\r\n"
    with lab.requests_seen() as seen:
        answer = lab.ask(STATIC, request("POST", "/echo", STATIC, "Transfer-Encoding: chunked", body=body), "POST")
    require(seen and seen[0][1] == "abcA\r\n0\r\n\r\nB", f"the server got {seen}")
    require(answer["body"] == "len=12", f"the answer is {answer['body']!r}")


@check("wire", "AC-11 a chunk that contains CRLF 0 CRLF does not end the answer")
def _chunk_zero(lab: Lab) -> None:
    lab.running_proxy()
    answer = lab.ask(STATIC, request("GET", "/chunkzero", STATIC))
    require(answer["body"] == "A\r\n0\r\n\r\nB", f"the body is {answer['body']!r}")


@check("wire", "AC-11 an answer without a length arrives complete")
def _close_delimited(lab: Lab) -> None:
    lab.running_proxy()
    answer = lab.ask(STATIC, request("GET", "/closed", STATIC), timeout=5)
    require(answer["body"] == "firstsecond", f"the body is {answer['body']!r}")


def _require_quick_empty(lab: Lab, method: str, path: str, status: int) -> dict:
    """The next request on the same connection proves that no byte of a body is left."""
    lab.running_proxy()
    steps = [{"send": request(method, path, STATIC)}, {"response": method}]
    steps += [{"send": request("GET", "/echo", STATIC)}, {"response": "GET"}]
    result = lab.talk(STATIC, *steps, timeout=5)
    require(len(result["steps"]) == 2, f"only {len(result['steps'])} answers: {result['error']}")
    answer, following = result["steps"]
    require(answer["status"] == status and not answer["body"], f"the answer is {answer}")
    require(following["body"] == "len=0", f"the next answer is {following}")
    return answer


@check("wire", "AC-11 HEAD gets the length and no body")
def _head(lab: Lab) -> None:
    answer = _require_quick_empty(lab, "HEAD", "/size", 200)
    require(_header(answer, "Content-Length") == "5", f"the length is {_header(answer, 'Content-Length')}")


@check("wire", "AC-11 an answer 204 does not wait for a body")
def _no_content(lab: Lab) -> None:
    _require_quick_empty(lab, "GET", "/204", 204)


@check("wire", "AC-11 an answer 304 does not wait for a body")
def _not_modified(lab: Lab) -> None:
    _require_quick_empty(lab, "GET", "/304", 304)


@check("wire", "AC-11 a client that waits for 100-continue gets one final answer")
def _expect_continue(lab: Lab) -> None:
    lab.running_proxy()
    head = request("POST", "/echo", STATIC, "Expect: 100-continue", "Content-Length: 3")
    with lab.requests_seen() as seen:
        result = lab.talk(STATIC, {"send": head}, {"read": 1.5}, {"send": "abc"}, {"read": 2})
    require(len(result["steps"]) == 2, f"no answer: {result['error']}")
    first, second = (step["data"] for step in result["steps"])
    require(first == "" or first.startswith("HTTP/1.1 100"), f"before the body: {first!r}")
    require(second.count("HTTP/1.1 ") == 1 and second.endswith("len=3"), f"after the body: {second!r}")
    require([body for _, body in seen] == ["abc"], f"the server got {seen}")


@check("wire", "AC-11 a client that offers HTTP/2 gets HTTP/1.1")
def _no_http2(lab: Lab) -> None:
    lab.running_proxy()
    result = lab.talk(STATIC, {"send": request("GET", "/echo", STATIC)}, {"response": "GET"}, alpn=["h2", "http/1.1"])
    require(result["alpn"] != "h2", "the proxy chose HTTP/2")
    require(result["steps"] and result["steps"][0]["status"] == 200, f"no answer: {result['error']}")


@check("large", "AC-11 a body of 10 MiB is accepted")
def _largest_body(lab: Lab) -> None:
    lab.running_proxy()
    steps = [{"send": request("POST", "/echo", STATIC, f"Content-Length: {LIMIT}")}]
    steps += [{"send": "x" * 1024, "times": LIMIT // 1024}, {"response": "POST"}]
    result = lab.talk(STATIC, *steps, timeout=30)
    require(result["steps"] and result["steps"][0]["body"] == f"len={LIMIT}", f"no answer: {result['error']}")


def _require_refused(lab: Lab, *steps: dict) -> None:
    lab.running_proxy()
    with lab.requests_seen() as seen:
        result = lab.talk(STATIC, *steps, {"response": "POST"}, timeout=10)
    statuses = [answer["status"] for answer in result["steps"]]
    require(not [head for head, _ in seen], "the request arrived at the game server")
    require(not statuses or statuses[0] in (400, 413), f"the status is {statuses}")
    require("TimeoutError" not in (result["error"] or ""), "the client waits for an answer")
    after = lab.ask(STATIC, request("GET", "/echo", STATIC))
    require(after["status"] == 200, "the proxy does not work after the refusal")


@check("large", "AC-11 a body over 10 MiB is refused")
def _too_large(lab: Lab) -> None:
    _require_refused(lab, {"send": request("POST", "/echo", STATIC, f"Content-Length: {LIMIT + 1}")})


@check("large", "AC-11 a chunked body over 10 MiB is refused")
def _too_large_chunked(lab: Lab) -> None:
    chunk = "400\r\n" + "x" * 1024 + "\r\n"
    head = {"send": request("POST", "/echo", STATIC, "Transfer-Encoding: chunked")}
    _require_refused(lab, head, {"send": chunk, "times": LIMIT // 1024 + 1})


# Failures


def _require_failure(lab: Lab, host: str, status: int, **options: object) -> None:
    program = lab.running_proxy()
    position = program.position()
    answer = lab.ask(host, request("GET", "/echo", host), **options)
    time.sleep(0.5)
    text = visible(program.since(position))
    lab.note("console", text)
    require(answer["status"] == status, f"the status is {answer['status']}")
    lines = [line for line in text.splitlines() if PROBLEM.search(line)]
    require(len(lines) == 1, f"{len(lines)} console lines describe the failure: {lines}")


@check("down", "AC-12 a server that refuses the connection gives 502 and one line")
def _refused_connection(lab: Lab) -> None:
    lab.running_proxy()
    lab.upstream.down()
    try:
        _require_failure(lab, STATIC, 502)
    finally:
        lab.upstream.up()


@check("slow-server", "AC-12 a server that never answers gives 504 and one line")
def _timeout(lab: Lab) -> None:
    lab.running_proxy()
    lab.upstream.behavior = "stall"
    _require_failure(lab, STATIC, 504, timeout=45)


def _require_untrusted(lab: Lab, host: str) -> None:
    lab.running_proxy()
    before = len(lab.upstream.connections)
    try:
        _require_failure(lab, host, 502)
    finally:
        made = lab.upstream.connections[before:]
        received = b"".join(connection.received for connection in made)
        lab.note("bytes at the server", received)
    require(made, "the program did not try to connect, so this proves nothing")
    require(not received, "the server with the wrong certificate got the request")


@check("wire", "AC-12 a certificate with another name is a failure")
def _wrong_name(lab: Lab) -> None:
    _require_untrusted(lab, DISCOVERY)


@check("wire", "AC-12 a certificate from an unknown issuer is a failure")
def _wrong_issuer(lab: Lab) -> None:
    _require_untrusted(lab, REPORT)


def _add_wrong_server_name(title: str, name: str) -> None:
    @check("wire", f"AC-13 a client with {title} gets nothing")
    def _run(lab: Lab) -> None:
        lab.running_proxy()
        before = len(lab.upstream.connections)
        result = lab.talk(STATIC, {"send": request("GET", "/season", STATIC)}, {"read": 3}, sni=name)
        data = "".join(step["data"] for step in result["steps"])
        lab.require_arrival(result)
        require("HTTP/" not in data, f"the client got {data[:80]!r}")
        require(len(lab.upstream.connections) == before, "the program connected to the game server")
        lab.ask(STATIC, request("GET", "/echo", STATIC))
        require(len(lab.upstream.connections) > before, "the control request did not reach the game server")


_add_wrong_server_name("no server name", "")
_add_wrong_server_name("an unknown server name", "example.com")


# The console


@check("wire", "AC-14 the console does not show a query string")
def _no_query(lab: Lab) -> None:
    program = lab.running_proxy()
    position = program.position()
    lab.ask(STATIC, request("GET", "/echo?ticket=s3cret", STATIC))
    time.sleep(0.3)
    text = program.since(position)
    lab.note("console", text)
    require("/echo" in text, "the console does not show the request, so this proves nothing")
    require("s3cret" not in text and "ticket" not in text, "the console shows the query string")


def _require_clean_console(lab: Lab, position: int) -> None:
    time.sleep(0.3)
    text = lab.running_proxy().since(position)
    lab.note("console", repr(text))
    found = re.findall(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f]", text)
    require(not found, f"the console got the control characters {sorted(set(found))}")


@check("wire", "AC-14 a path cannot write control characters to the console")
def _control_in_path(lab: Lab) -> None:
    position = lab.running_proxy().position()
    result = lab.talk(STATIC, {"send": request("GET", "/ec\x1b[31mho\x07", STATIC)}, {"read": 2})
    lab.require_arrival(result)
    _require_clean_console(lab, position)


@check("wire", "AC-14 a server name cannot write control characters to the console")
def _control_in_name(lab: Lab) -> None:
    position = lab.running_proxy().position()
    result = lab.talk(STATIC, {"send": request("GET", "/", STATIC)}, {"read": 2}, sni="evil\x1b[31m.example")
    lab.require_arrival(result)
    _require_clean_console(lab, position)
