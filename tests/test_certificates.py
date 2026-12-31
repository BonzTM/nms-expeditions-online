"""The certificates must pass a strict validator. The criteria are in specs/0001-release-1-1-3.md."""

import datetime
import gc
import ipaddress
import ssl

import pytest
from cryptography import x509
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import ExtendedKeyUsageOID

from nms_expeditions_online import certificates
from nms_expeditions_online.certificates import CA_CERT_NAME, create_session_certificates
from nms_expeditions_online.game_hosts import NMS_HOSTNAMES

CRL_URL = "http://127.0.0.1:18625"


@pytest.fixture(scope="module")
def session():
    return create_session_certificates(NMS_HOSTNAMES, CRL_URL)


def _handshake(authority, server_context, hostname):
    client_context = ssl.create_default_context(cadata=authority.pem())
    client_context.verify_flags |= ssl.VERIFY_X509_STRICT  # the default since Python 3.13
    to_server, to_client = ssl.MemoryBIO(), ssl.MemoryBIO()
    client = client_context.wrap_bio(to_client, to_server, server_hostname=hostname)
    server = server_context.wrap_bio(to_server, to_client, server_side=True)
    pending = [client, server]
    for _ in range(10):
        for side in list(pending):
            try:
                side.do_handshake()
                pending.remove(side)
            except ssl.SSLWantReadError:
                pass
        if not pending:
            return client
    raise AssertionError("the handshake did not finish")


def _leaf(session):
    client = _handshake(*session, NMS_HOSTNAMES[0])
    return x509.load_der_x509_certificate(client.getpeercert(binary_form=True))


@pytest.mark.parametrize("hostname", NMS_HOSTNAMES)
def test_ac15_a_strict_client_accepts_every_game_host(session, hostname):
    assert _handshake(*session, hostname).version().startswith("TLS")


def test_ac15_another_host_is_rejected(session):
    with pytest.raises(ssl.SSLCertVerificationError, match="Hostname mismatch"):
        _handshake(*session, "example.com")


@pytest.mark.parametrize(
    ("hostname", "expected"),
    [("example.com", "permitted"), ("nomanssky.com", "permitted"), ("127.0.0.1", "excluded"), ("::1", "excluded")],
)
def test_ac15_the_same_authority_cannot_vouch_for_another_name(monkeypatch, hostname, expected):
    """Sign another name with a real authority of the program. The constraints, not the host name, must refuse it."""
    sign, name = certificates._sign_server, certificates._name

    def sign_other(ca_key, public_key, _hostnames, crl_url, validity):
        with monkeypatch.context() as patch:
            if expected == "excluded":
                patch.setattr(certificates.x509, "DNSName", lambda n: x509.IPAddress(ipaddress.ip_address(n)))
            # A permitted common name, so that only the alternative name can break the rule.
            patch.setattr(certificates, "_name", lambda n: name(n if n == CA_CERT_NAME else NMS_HOSTNAMES[0]))
            return sign(ca_key, public_key, [hostname], crl_url, validity)

    monkeypatch.setattr(certificates, "_sign_server", sign_other)
    session = create_session_certificates(NMS_HOSTNAMES, CRL_URL)
    with pytest.raises(ssl.SSLCertVerificationError, match=f"{expected} subtree violation"):
        _handshake(*session, hostname)


def test_ac15_the_authority_can_only_sign_servers(session):
    authority = x509.load_der_x509_certificate(session[0].certificate)
    basic = authority.extensions.get_extension_for_class(x509.BasicConstraints)
    usage = authority.extensions.get_extension_for_class(x509.KeyUsage)
    constraints = authority.extensions.get_extension_for_class(x509.NameConstraints)
    assert (basic.critical, basic.value.ca, basic.value.path_length) == (True, True, 0)
    assert (usage.critical, usage.value.key_cert_sign, usage.value.crl_sign) == (True, True, True)
    assert (usage.value.digital_signature, usage.value.key_encipherment) == (False, False)
    assert constraints.critical
    assert [name.value for name in constraints.value.permitted_subtrees] == NMS_HOSTNAMES


def test_ac15_the_server_certificate_is_short_lived_and_only_for_servers(session):
    leaf = _leaf(session)
    now = datetime.datetime.now(datetime.timezone.utc)
    assert now - leaf.not_valid_before_utc > datetime.timedelta(minutes=30)
    assert datetime.timedelta(hours=47) < leaf.not_valid_after_utc - now <= datetime.timedelta(hours=48)
    usage = leaf.extensions.get_extension_for_class(x509.ExtendedKeyUsage).value
    assert list(usage) == [ExtendedKeyUsageOID.SERVER_AUTH]
    serial = x509.load_der_x509_certificate(session[0].certificate).serial_number
    assert session[0].crl_path == f"/crl/{serial:x}"
    points = leaf.extensions.get_extension_for_class(x509.CRLDistributionPoints).value
    assert points[0].full_name[0].value == CRL_URL + session[0].crl_path


def test_ac15_the_revocation_list_is_empty_and_signed_by_the_authority(session):
    authority = x509.load_der_x509_certificate(session[0].certificate)
    revoked = x509.load_der_x509_crl(session[0].revocation_list)
    assert len(revoked) == 0
    assert revoked.is_signature_valid(authority.public_key())
    assert revoked.next_update_utc > datetime.datetime.now(datetime.timezone.utc)


def test_ac15_no_private_key_stays_in_memory_objects(session):
    """Follow every reference from the result. The control finds a key that is really there."""

    def holds_key(root):
        seen, todo = set(), [root]
        while todo:
            item = todo.pop()
            if isinstance(item, rsa.RSAPrivateKey):
                return True
            if id(item) not in seen and not isinstance(item, type(gc)):
                seen.add(id(item))
                todo += [r for r in gc.get_referents(item) if not isinstance(r, (type, type(gc), type(_leaf)))]
        return False

    assert not holds_key(session)
    assert holds_key([*session, certificates._new_key()])


def test_ac17_the_key_file_is_private_encrypted_and_deleted(monkeypatch, tmp_path):
    monkeypatch.setattr("tempfile.tempdir", str(tmp_path))
    seen = []

    class Context(ssl.SSLContext):
        def load_cert_chain(self, path, password=None):
            seen.append((open(path, "rb").read(), (tmp_path / path).parent.stat().st_mode & 0o777))
            super().load_cert_chain(path, password=password)
            raise ssl.SSLError("a late failure")

    monkeypatch.setattr(certificates.ssl, "SSLContext", Context)
    with pytest.raises(ssl.SSLError, match="a late failure"):
        create_session_certificates(NMS_HOSTNAMES, CRL_URL)
    content, mode = seen[0]
    assert b"BEGIN ENCRYPTED PRIVATE KEY" in content and b"BEGIN PRIVATE KEY" not in content
    assert mode == 0o700 or ssl.sys.platform == "win32"
    assert list(tmp_path.iterdir()) == []
