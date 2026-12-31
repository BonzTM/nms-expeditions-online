"""A TLS server on loopback that plays the four real servers and records the raw bytes that it receives."""

import datetime
import socket
import ssl
import threading
import time

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import NameOID

AUTH = "merged-nms-auth.nomanssky.com"
STATIC = "merged-nms-static.nomanssky.com"
DISCOVERY = "merged-nms-discovery.nomanssky.com"
CONTENT_REPORT = "merged-nms-contentreport.nomanssky.com"
GAME_HOSTS = [AUTH, STATIC, DISCOVERY, CONTENT_REPORT]


def _sign(name, issuer, issuer_key, key, extensions):
    now = datetime.datetime.now(datetime.timezone.utc)
    builder = (
        x509.CertificateBuilder()
        .subject_name(x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, name)]))
        .issuer_name(x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, issuer)]))
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - datetime.timedelta(hours=1))
        .not_valid_after(now + datetime.timedelta(hours=1))
        .add_extension(x509.SubjectKeyIdentifier.from_public_key(key.public_key()), critical=False)
        .add_extension(x509.AuthorityKeyIdentifier.from_issuer_public_key(issuer_key.public_key()), critical=False)
    )
    for extension, critical in extensions:
        builder = builder.add_extension(extension, critical)
    return builder.sign(issuer_key, hashes.SHA256()).public_bytes(serialization.Encoding.PEM)


def make_certificates(directory, names=GAME_HOSTS):
    """Write a CA and a server certificate. Return the CA path and the path of the certificate with its key."""
    ca_key, key = ec.generate_private_key(ec.SECP256R1()), ec.generate_private_key(ec.SECP256R1())
    usage = dict.fromkeys(
        ("digital_signature", "content_commitment", "key_encipherment", "data_encipherment", "key_agreement"), False
    )
    usage |= {"key_cert_sign": True, "crl_sign": True, "encipher_only": False, "decipher_only": False}
    ca = _sign(
        "Fake upstream CA",
        "Fake upstream CA",
        ca_key,
        ca_key,
        [(x509.BasicConstraints(ca=True, path_length=0), True), (x509.KeyUsage(**usage), True)],
    )
    leaf = _sign(
        names[0],
        "Fake upstream CA",
        ca_key,
        key,
        [(x509.SubjectAlternativeName([x509.DNSName(name) for name in names]), False)],
    )
    key_pem = key.private_bytes(
        serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()
    )
    ca_path, leaf_path = directory / "upstream-ca.pem", directory / "upstream.pem"
    ca_path.write_bytes(ca)
    leaf_path.write_bytes(leaf + key_pem)
    return ca_path, leaf_path


def reply(body=b"", *headers, status="200 OK"):
    """Build an answer with a length."""
    lines = [f"HTTP/1.1 {status}", *headers, f"Content-Length: {len(body)}"]
    return "\r\n".join(lines).encode("latin-1") + b"\r\n\r\n" + body


class Stall:
    """Send the first bytes, then nothing until the client leaves."""

    def __init__(self, first=b""):
        self.first = first


class Drip:
    """Send one byte after another, so that no single read times out."""

    def __init__(self, first, interval=0.1):
        self.first = first
        self.interval = interval


class FakeUpstream:
    """Answers by path. An unknown path gets 404. The connection closes after each answer."""

    def __init__(self, directory, names=GAME_HOSTS):
        self.ca_path, leaf_path = make_certificates(directory, names)
        self.answers = {}
        self.requests = []  # the raw bytes of each request
        self.connections = 0
        self._context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        self._context.load_cert_chain(leaf_path)
        self._stopped = threading.Event()
        self._listener = socket.create_server(("127.0.0.1", 0))
        self._listener.settimeout(0.02)
        self.port = self._listener.getsockname()[1]
        self._thread = threading.Thread(target=self._accept, daemon=True)
        self._thread.start()

    def close(self):
        self._stopped.set()
        self._thread.join(5)
        self._listener.close()

    def _accept(self):
        while not self._stopped.is_set():
            try:
                raw, _ = self._listener.accept()
            except TimeoutError:
                continue
            self.connections += 1
            threading.Thread(target=self._serve, args=(raw,), daemon=True).start()

    def _serve(self, raw):
        raw.settimeout(5)
        try:
            with self._context.wrap_socket(raw, server_side=True) as tls:
                request = self._read_request(tls)
                if not request:
                    return
                self.requests.append(request)
                path = request.split(b" ", 2)[1].decode("latin-1")
                answer = self.answers.get(path, reply(b"unknown", status="404 Not Found"))
                self._answer(tls, answer(request) if callable(answer) else answer)
        except OSError:
            pass  # the proxy refused the certificate or closed the connection

    def _answer(self, tls, answer):
        if isinstance(answer, bytes):
            tls.sendall(answer)
            return
        tls.sendall(answer.first)
        for _ in range(100):
            if self._stopped.wait(getattr(answer, "interval", 0.1)):
                return
            if isinstance(answer, Drip):
                tls.sendall(b" ")

    @staticmethod
    def _read_request(tls):
        data = b""
        while b"\r\n\r\n" not in data:
            chunk = tls.recv(65536)
            if not chunk:
                return data
            data += chunk
        head, _, body = data.partition(b"\r\n\r\n")
        lengths = [line.split(b":")[1] for line in head.split(b"\r\n") if line.lower().startswith(b"content-length:")]
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            if lengths and len(body) >= int(lengths[0]):
                break
            if not lengths and (b"chunked" not in head.lower() or body.endswith(b"0\r\n\r\n")):
                break
            chunk = tls.recv(65536)
            if not chunk:
                break
            body += chunk
        return head + b"\r\n\r\n" + body
