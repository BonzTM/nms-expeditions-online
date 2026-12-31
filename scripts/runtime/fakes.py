"""A fake DNS server and a fake game server, for both runtime drivers.

They listen on the real addresses and ports, in a place that has no way to the real ones.
"""

import gzip
import json
import socket
import ssl
import struct
import subprocess
import threading
import time
from pathlib import Path

AUTH = "merged-nms-auth.nomanssky.com"
STATIC = "merged-nms-static.nomanssky.com"
DISCOVERY = "merged-nms-discovery.nomanssky.com"
REPORT = "merged-nms-contentreport.nomanssky.com"
HOSTS = (AUTH, STATIC, DISCOVERY, REPORT)

FIRST_DNS = "8.8.8.8"
SECOND_DNS = "1.1.1.1"
# 203.0.113.0/24 is reserved for documentation (RFC 5737), so no router forwards it.
UPSTREAM = "203.0.113.10"
DECOY = "203.0.113.66"

AUTH_ANSWER = (
    b'{"zeta":1,"token":"<a&b>\xc3\xa9","id":76561198000000001234,"ratio":1.10,'
    b'"settings":{"seasonData":{"currentSeason":1,"Hash":5,"StartDate":3,"EndDate":4,'
    b'"nextSeason":2,"nextStartDate":9,"other":9007199254740993},"x":[1.0]},"alpha":2}'
)
OPAQUE_ANSWER = bytes(range(256))


def _openssl(*arguments: str) -> None:
    subprocess.run(["openssl", *arguments], check=True, capture_output=True, timeout=60)


def _make_ca(folder: Path, name: str) -> None:
    _openssl(
        *("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", f"/CN={name}"),
        *("-addext", "keyUsage=critical,keyCertSign,cRLSign"),
        *("-keyout", str(folder / f"{name}.key"), "-out", str(folder / f"{name}.pem")),
    )


def _make_leaf(folder: Path, ca: str, name: str, hosts: tuple[str, ...]) -> ssl.SSLContext:
    base = folder / name
    extensions = folder / f"{name}.ext"
    names = ",".join(f"DNS:{host}" for host in hosts)
    extensions.write_text(
        f"subjectAltName={names}\nextendedKeyUsage=serverAuth\nkeyUsage=critical,digitalSignature,keyEncipherment\n"
        "basicConstraints=critical,CA:FALSE\nauthorityKeyIdentifier=keyid\n"
    )
    _openssl(
        *("req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=fake upstream"),
        *("-keyout", f"{base}.key", "-out", f"{base}.csr"),
    )
    _openssl(
        *("x509", "-req", "-in", f"{base}.csr", "-days", "2", "-extfile", str(extensions)),
        *("-CA", str(folder / f"{ca}.pem"), "-CAkey", str(folder / f"{ca}.key"), "-out", f"{base}.pem"),
    )
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(f"{base}.pem", f"{base}.key")
    return context


class FakeDNS:
    """Answers for the game hosts. `behavior` changes what the program meets."""

    def __init__(self, address: str) -> None:
        self.address = address
        self.behavior = "answer"
        self.queries: list[str] = []
        self._socket = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self._socket.bind((address, 53))
        self._other = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self._other.bind((DECOY, 0))
        threading.Thread(target=self._serve, daemon=True).start()

    def _serve(self) -> None:
        while True:
            try:
                query, client = self._socket.recvfrom(4096)
            except OSError:  # Windows reports a closed client port here.
                continue
            name, end = _read_question(query)
            self.queries.append(name)
            if self.behavior == "silent":
                continue
            self._send_bad_answer(query, end, client)
            self._socket.sendto(_dns_answer(query, name, end, UPSTREAM), client)

    def _send_bad_answer(self, query: bytes, end: int, client: tuple[str, int]) -> None:
        """Send a false answer first. It names an address that must never get a connection."""
        name, _ = _read_question(query)
        false = _dns_answer(query, name, end, DECOY)
        if self.behavior == "wrong-id":
            number = struct.unpack("!H", query[:2])[0] ^ 0x5555
            self._socket.sendto(struct.pack("!H", number) + false[2:], client)
        elif self.behavior == "wrong-source":
            self._other.sendto(false, client)
        elif self.behavior == "wrong-question":
            other = b"\x07example\x03com\x00\x00\x01\x00\x01"
            self._socket.sendto(false[:12] + other + false[end:], client)
        else:
            return
        time.sleep(0.05)


def _read_question(query: bytes) -> tuple[str, int]:
    labels, position = [], 12
    while query[position]:
        size = query[position]
        labels.append(query[position + 1 : position + 1 + size].decode("latin-1"))
        position += 1 + size
    return ".".join(labels), position + 5


def _dns_answer(query: bytes, name: str, end: int, address: str) -> bytes:
    """Answer with an alias and an address, because the real names are aliases too."""
    question = query[12:end]
    kind = struct.unpack("!H", question[-4:-2])[0]
    if name.lower() not in HOSTS:
        return query[:2] + b"\x81\x83\x00\x01\x00\x00\x00\x00\x00\x00" + question
    if kind != 1:
        return query[:2] + b"\x81\x80\x00\x01\x00\x00\x00\x00\x00\x00" + question
    alias = b"\x04edge\x04test\x00"
    first = b"\xc0\x0c" + struct.pack("!HHIH", 5, 1, 60, len(alias)) + alias
    second = alias + struct.pack("!HHIH", 1, 1, 60, 4) + socket.inet_aton(address)
    return query[:2] + b"\x81\x80\x00\x01\x00\x02\x00\x00\x00\x00" + question + first + second


class Connection:
    """What the fake game server saw of one connection."""

    def __init__(self) -> None:
        self.name: str | None = None
        self.received = b""
        self.requests: list[tuple[bytes, bytes]] = []


class FakeUpstream:
    """The game server. `behavior` is normal, stall or refuse (status 403)."""

    def __init__(self, folder: Path) -> None:
        folder.mkdir(parents=True, exist_ok=True)
        _make_ca(folder, "trusted-ca")
        _make_ca(folder, "unknown-ca")
        self.ca_file = folder / "trusted-ca.pem"
        self.behavior = "normal"
        self.connections: list[Connection] = []
        self.decoy_connections = 0
        self._listener: socket.socket | None = None
        self._context = _make_leaf(folder, "trusted-ca", "good", (AUTH, STATIC))
        # The certificate for discovery has another name. The one for reports has an unknown issuer.
        self._special = {
            DISCOVERY: _make_leaf(folder, "trusted-ca", "wrong-name", ("other.example",)),
            REPORT: _make_leaf(folder, "unknown-ca", "wrong-issuer", (REPORT,)),
        }
        self._context.sni_callback = self._choose
        self.up()
        threading.Thread(target=self._serve_decoy, daemon=True).start()

    def up(self) -> None:
        self._listener = socket.create_server((UPSTREAM, 443), backlog=64)
        threading.Thread(target=self._serve, args=(self._listener,), daemon=True).start()

    def down(self) -> None:
        if self._listener:
            # A blocked accept keeps the port open on Linux. shutdown wakes it.
            try:
                self._listener.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            self._listener.close()
            self._listener = None

    def _serve_decoy(self) -> None:
        with socket.create_server((DECOY, 443)) as listener:
            while True:
                client, _ = listener.accept()
                self.decoy_connections += 1
                client.close()

    def _choose(self, tls: ssl.SSLSocket, name: str | None, _context: ssl.SSLContext) -> None:
        tls.fake_name = name  # type: ignore[attr-defined]
        if name in self._special:
            tls.context = self._special[name]

    def _serve(self, listener: socket.socket) -> None:
        while True:
            try:
                client, _ = listener.accept()
            except OSError:
                return
            threading.Thread(target=self._talk, args=(client,), daemon=True).start()

    def _talk(self, client: socket.socket) -> None:
        connection = Connection()
        self.connections.append(connection)
        client.settimeout(60)
        try:
            with self._context.wrap_socket(client, server_side=True) as tls:
                connection.name = getattr(tls, "fake_name", None)
                while self._answer_one(tls, connection):
                    pass
        except OSError:
            pass  # The program closed the connection. The record above is what counts.
        finally:
            client.close()

    def _answer_one(self, tls: ssl.SSLSocket, connection: Connection) -> bool:
        head, body = _read_request(tls, connection)
        if not head:
            return False
        connection.requests.append((head, body))
        if self.behavior == "stall":
            time.sleep(60)
            return False
        return _answer(tls, head, body, refuse=self.behavior == "refuse")


def _read_request(tls: ssl.SSLSocket, connection: Connection) -> tuple[bytes, bytes]:
    data = b""

    def more() -> bool:
        nonlocal data
        part = tls.recv(65536)
        data += part
        connection.received += part
        return bool(part)

    while b"\r\n\r\n" not in data:
        if not more():
            return b"", b""
    head, _, _ = data.partition(b"\r\n\r\n")
    start = len(head) + 4
    fields = {key.strip().lower(): value.strip() for key, value in _fields(head)}
    if fields.get("expect", "").lower() == "100-continue":
        tls.sendall(b"HTTP/1.1 100 Continue\r\n\r\n")
    if "chunked" in fields.get("transfer-encoding", "").lower():
        while (body := unchunk(data[start:])) is None:
            if not more():
                return head, data[start:]
        return head, body
    size = int(fields.get("content-length", "0"))
    while len(data) < start + size and more():
        pass
    return head, data[start : start + size]


def _fields(head: bytes) -> list[tuple[str, str]]:
    lines = head.decode("latin-1").split("\r\n")[1:]
    return [(line.partition(":")[0], line.partition(":")[2]) for line in lines]


def unchunk(data: bytes) -> bytes | None:
    """Decode a chunked body. None means that the end is still missing."""
    body, position = b"", 0
    while (end := data.find(b"\r\n", position)) >= 0:
        size = int(data[position:end].split(b";")[0], 16)
        if size == 0:
            return body if data.find(b"\r\n", end + 2) >= 0 else None
        body += data[end + 2 : end + 2 + size]
        position = end + 2 + size + 2
    return None


def _chunks(*parts: bytes) -> bytes:
    return b"".join(b"%x\r\n%s\r\n" % (len(part), part) for part in parts) + b"0\r\n\r\n"


def _reply(status: str, body: bytes, *extra: str) -> bytes:
    head = [f"HTTP/1.1 {status}", "Request-Id: abc", "X-Odd_Name: 1", *extra, f"Content-Length: {len(body)}"]
    return "\r\n".join(head).encode() + b"\r\n\r\n" + body


def _answer(tls: ssl.SSLSocket, head: bytes, body: bytes, *, refuse: bool) -> bool:
    """Send one answer. Return False when the answer ends with the connection."""
    method, target, _ = head.split(b"\r\n")[0].decode("latin-1").split(" ", 2)
    path = target.partition("?")[0]
    mode = {key.lower(): value.strip() for key, value in _fields(head)}.get("x-mode", "plain")
    if refuse:
        tls.sendall(_reply("403 Forbidden", b"no", "Content-Type: text/plain"))
    elif path == "/Steam":
        tls.sendall(_auth_reply(mode))
    elif path == "/season":
        tls.sendall(_reply("200 OK", b'{"SeasonId":1}', "Content-Type: application/json"))
    elif path == "/chunkzero":
        start = b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n"
        first = b"A\r\n0\r\n\r\n"
        tls.sendall(start + b"%x\r\n%s\r\n" % (len(first), first))
        time.sleep(0.2)
        tls.sendall(_chunks(b"B"))
    elif path == "/closed":
        tls.sendall(b"HTTP/1.1 200 OK\r\nX-Odd_Name: 1\r\n\r\nfirst")
        time.sleep(0.1)
        tls.sendall(b"second")
        return False
    elif path == "/size":
        tls.sendall(_reply("200 OK", b"" if method == "HEAD" else b"12345").replace(b"Length: 0", b"Length: 5"))
    elif path in ("/204", "/304"):
        tls.sendall(f"HTTP/1.1 {path[1:]} Nothing\r\nETag: x\r\n\r\n".encode())
    else:
        tls.sendall(_reply("200 OK", b"len=%d" % len(body)))
    return True


def _auth_reply(mode: str) -> bytes:
    kind = "Content-Type: application/json"
    if mode == "chunked":
        start = f"HTTP/1.1 200 OK\r\nRequest-Id: abc\r\n{kind}\r\nTransfer-Encoding: chunked\r\n\r\n"
        return start.encode() + _chunks(AUTH_ANSWER[:50], AUTH_ANSWER[50:])
    if mode == "gzip":
        return _reply("200 OK", gzip.compress(AUTH_ANSWER), kind, "Content-Encoding: gzip")
    if mode == "opaque":
        return _reply("200 OK", OPAQUE_ANSWER, "Content-Encoding: br")
    if mode == "text":
        return _reply("200 OK", b"maintenance", "Content-Type: text/plain")
    return _reply("200 OK", AUTH_ANSWER, kind)


def expected_auth(expedition: dict) -> dict:
    """The answer of /Steam after the patch: the same document with the chosen season."""
    answer = json.loads(AUTH_ANSWER)
    answer["settings"]["seasonData"].update(
        currentSeason=expedition["SeasonId"],
        Hash=expedition["Hash"],
        StartDate=expedition["StartTimeUTC"],
        EndDate=expedition["EndTimeUTC"],
        nextSeason=0,
        nextStartDate=0,
    )
    return answer
