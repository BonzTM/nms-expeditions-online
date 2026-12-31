"""The certificate authority of one session, its server certificate and its revocation list."""

import datetime
import ipaddress
import os
import secrets
import ssl
import tempfile
from collections.abc import Sequence
from dataclasses import dataclass

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import ExtendedKeyUsageOID, NameOID

CA_CERT_NAME = "NMS Expedition Proxy CA"
VALIDITY = datetime.timedelta(hours=48)
# A clock that is a little wrong must not make the certificates "not yet valid".
BACKDATE = datetime.timedelta(hours=1)


@dataclass(frozen=True)
class Authority:
    """The public part of the authority. Its private key does not exist any more."""

    certificate: bytes
    revocation_list: bytes
    crl_path: str

    def pem(self) -> str:
        return ssl.DER_cert_to_PEM_cert(self.certificate)


@dataclass(frozen=True)
class _Validity:
    start: datetime.datetime
    end: datetime.datetime


def _new_key() -> rsa.RSAPrivateKey:
    return rsa.generate_private_key(public_exponent=65537, key_size=2048)


def _name(text: str) -> x509.Name:
    return x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, text)])


def _key_usage(*, signs_certificates: bool) -> x509.KeyUsage:
    return x509.KeyUsage(
        digital_signature=not signs_certificates,
        key_encipherment=not signs_certificates,
        key_cert_sign=signs_certificates,
        crl_sign=signs_certificates,
        content_commitment=False,
        data_encipherment=False,
        key_agreement=False,
        encipher_only=False,
        decipher_only=False,
    )


def _certificate_builder(name: str, public_key: rsa.RSAPublicKey, validity: _Validity) -> x509.CertificateBuilder:
    return (
        x509.CertificateBuilder()
        .subject_name(_name(name))
        .issuer_name(_name(CA_CERT_NAME))
        .public_key(public_key)
        .serial_number(x509.random_serial_number())
        .not_valid_before(validity.start)
        .not_valid_after(validity.end)
        .add_extension(x509.SubjectKeyIdentifier.from_public_key(public_key), critical=False)
    )


def _sign_authority(key: rsa.RSAPrivateKey, hostnames: Sequence[str], validity: _Validity) -> x509.Certificate:
    """Sign a root that can only vouch for the given names, and for no IP address."""
    constraints = x509.NameConstraints(
        permitted_subtrees=[x509.DNSName(name) for name in hostnames],
        excluded_subtrees=[
            x509.IPAddress(ipaddress.IPv4Network("0.0.0.0/0")),
            x509.IPAddress(ipaddress.IPv6Network("::/0")),
        ],
    )
    return (
        _certificate_builder(CA_CERT_NAME, key.public_key(), validity)
        .add_extension(x509.BasicConstraints(ca=True, path_length=0), critical=True)
        .add_extension(_key_usage(signs_certificates=True), critical=True)
        .add_extension(constraints, critical=True)
        .sign(key, hashes.SHA256())
    )


def _sign_server(
    ca_key: rsa.RSAPrivateKey,
    public_key: rsa.RSAPublicKey,
    hostnames: Sequence[str],
    crl_url: str,
    validity: _Validity,
) -> x509.Certificate:
    """Sign the certificate for the game. Some validators also check the common name, so it is a permitted name."""
    crl_point = x509.DistributionPoint(
        full_name=[x509.UniformResourceIdentifier(crl_url)], relative_name=None, reasons=None, crl_issuer=None
    )
    return (
        _certificate_builder(hostnames[0], public_key, validity)
        .add_extension(x509.BasicConstraints(ca=False, path_length=None), critical=True)
        .add_extension(_key_usage(signs_certificates=False), critical=True)
        .add_extension(x509.ExtendedKeyUsage([ExtendedKeyUsageOID.SERVER_AUTH]), critical=False)
        .add_extension(x509.SubjectAlternativeName([x509.DNSName(name) for name in hostnames]), critical=False)
        .add_extension(x509.AuthorityKeyIdentifier.from_issuer_public_key(ca_key.public_key()), critical=False)
        .add_extension(x509.CRLDistributionPoints([crl_point]), critical=False)
        .sign(ca_key, hashes.SHA256())
    )


def _sign_revocation_list(ca_key: rsa.RSAPrivateKey, validity: _Validity) -> bytes:
    """Sign an empty list. Windows checks the revocation of each certificate and needs one."""
    return (
        x509.CertificateRevocationListBuilder()
        .issuer_name(_name(CA_CERT_NAME))
        .last_update(validity.start)
        .next_update(validity.end)
        .add_extension(x509.AuthorityKeyIdentifier.from_issuer_public_key(ca_key.public_key()), critical=False)
        .add_extension(x509.CRLNumber(1), critical=False)
        .sign(ca_key, hashes.SHA256())
        .public_bytes(serialization.Encoding.DER)
    )


def _load_into_context(context: ssl.SSLContext, certificate: x509.Certificate, key: rsa.RSAPrivateKey) -> None:
    """Load the certificate and its key. Python accepts only a file, so the key in it is encrypted."""
    password = secrets.token_bytes(32).hex().encode()
    pem = certificate.public_bytes(serialization.Encoding.PEM) + key.private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.PKCS8,
        serialization.BestAvailableEncryption(password),
    )
    with tempfile.TemporaryDirectory(prefix="nms-expeditions-") as directory:
        path = os.path.join(directory, "server.pem")
        with open(path, "wb") as file:
            file.write(pem)
        context.load_cert_chain(path, password=password)


def create_session_certificates(
    hostnames: Sequence[str], crl_server: str, now: datetime.datetime | None = None
) -> tuple[Authority, ssl.SSLContext]:
    """Create an authority and a TLS server context for the names.

    crl_server is the start of the address of the revocation list. The path contains the serial number of the
    authority, because Windows keeps a list by its address until it expires, and the next run has another authority.

    The private key of the authority lives only inside this call, so nobody can sign more certificates later.
    """
    now = now or datetime.datetime.now(datetime.timezone.utc)
    validity = _Validity(now - BACKDATE, now + VALIDITY)
    ca_key, server_key = _new_key(), _new_key()
    ca_certificate = _sign_authority(ca_key, hostnames, validity)
    crl_path = f"/crl/{ca_certificate.serial_number:x}"
    server_certificate = _sign_server(ca_key, server_key.public_key(), hostnames, crl_server + crl_path, validity)
    authority = Authority(
        certificate=ca_certificate.public_bytes(serialization.Encoding.DER),
        revocation_list=_sign_revocation_list(ca_key, validity),
        crl_path=crl_path,
    )
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    _load_into_context(context, server_certificate, server_key)
    return authority, context
