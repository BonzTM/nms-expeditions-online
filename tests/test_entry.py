"""The environment does not change what a program with root rights trusts. See the invariants in AGENTS.md."""

import os
import subprocess
import sys

import pytest

SHOW_ROOTS = "import ssl; print(len(ssl.create_default_context().get_ca_certs()))"


def count_roots(code, **variables):
    environment = {name: value for name, value in os.environ.items() if not name.startswith(("SSL", "OPENSSL"))}
    done = subprocess.run(
        [sys.executable, "-c", code], env=environment | variables, capture_output=True, text=True, timeout=30
    )
    assert done.returncode == 0, done.stderr
    return int(done.stdout)


def test_the_environment_does_not_change_the_trusted_authorities(certificate_file):
    usual = count_roots(SHOW_ROOTS)
    changed = {"SSL_CERT_FILE": str(certificate_file), "SSL_CERT_DIR": str(certificate_file.parent)}
    assert count_roots(SHOW_ROOTS, **changed) != usual  # the control: the variables work without the program
    assert count_roots("import nms_expeditions_online.__main__; " + SHOW_ROOTS, **changed) == usual


@pytest.mark.parametrize("name", ["OPENSSL_CONF", "OPENSSL_MODULES", "OPENSSL_ENGINES", "SSLKEYLOGFILE"])
def test_the_environment_does_not_configure_openssl(name, tmp_path):
    code = f"import nms_expeditions_online.__main__, os; print(int({name!r} in os.environ))"
    assert count_roots(code, **{name: str(tmp_path / "x")}) == 0


@pytest.fixture
def certificate_file(tmp_path):
    from nms_expeditions_online.certificates import create_session_certificates
    from nms_expeditions_online.game_hosts import NMS_HOSTNAMES

    authority, _ = create_session_certificates(NMS_HOSTNAMES, "http://127.0.0.1:1")
    path = tmp_path / "other.pem"
    path.write_text(authority.pem())
    return path
