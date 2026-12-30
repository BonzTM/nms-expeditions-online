"""The generated certificates must work in a real TLS handshake."""

import os
import ssl

import pytest
from cryptography import x509
from cryptography.hazmat.primitives import serialization

from nms_expeditions_online import proxy
from nms_expeditions_online.dns_resolve import NMS_HOSTNAMES


@pytest.fixture
def server_files():
    proxy.init_ca()
    paths = proxy._make_server_cert()
    yield paths
    for path in paths:
        os.unlink(path)


def _handshake(server_files, hostname):
    server_context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    server_context.load_cert_chain(*server_files)
    client_context = ssl.create_default_context(cadata=proxy._ca_cert.public_bytes(serialization.Encoding.PEM).decode())
    # Python 3.13 added a strict profile that wants a key identifier. The game's TLS client does not use it.
    client_context.verify_flags &= ~ssl.VERIFY_X509_STRICT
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
            return client.version()
    raise AssertionError("the handshake did not finish")


@pytest.mark.parametrize("hostname", NMS_HOSTNAMES)
def test_client_that_trusts_the_ca_accepts_every_game_host(server_files, hostname):
    assert _handshake(server_files, hostname).startswith("TLS")


def test_other_host_is_rejected(server_files):
    with pytest.raises(ssl.SSLCertVerificationError):
        _handshake(server_files, "example.com")


def test_revocation_list_is_empty_and_signed_by_the_ca(server_files):
    revoked = x509.load_der_x509_crl(proxy._ca_crl_der)
    assert len(revoked) == 0
    assert revoked.is_signature_valid(proxy._ca_key.public_key())
