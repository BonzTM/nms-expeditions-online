"""Install and remove the session authority in the trust store of the system."""

import os
import ssl
import subprocess
import sys
import tempfile
from collections.abc import Callable, Sequence
from typing import Protocol

from nms_expeditions_online.certificates import CA_CERT_NAME
from nms_expeditions_online.platform_utils import _system32_path, is_windows

CERTUTIL_TIMEOUT = 30.0
REMOVE_COMMAND = f'certutil -delstore Root "{CA_CERT_NAME}"'
# One deletion can leave an older authority with the same name behind.
MAX_REMOVALS = 5


class TrustStore(Protocol):
    """A place where the system looks for trusted authorities. Both methods return a problem or None."""

    def install(self, certificate: bytes) -> str | None: ...

    def remove(self) -> str | None: ...


class NoTrustStore:
    """Linux: the game runs in Proton, which does not use the trust store of the system."""

    def install(self, certificate: bytes) -> str | None:
        return None

    def remove(self) -> str | None:
        return None


def run_certutil(arguments: Sequence[str]) -> str | None:
    """Run certutil with a time limit. Return None on success, or the reason of the failure.

    It gets its own hidden console, so Ctrl+C or a closed window does not stop it halfway.
    """
    try:
        result = subprocess.run(
            [_system32_path("certutil.exe"), *arguments],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=CERTUTIL_TIMEOUT,
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
            check=False,
        )
    except subprocess.TimeoutExpired:
        return f"certutil did not finish within {CERTUTIL_TIMEOUT:.0f} seconds"
    except OSError as error:
        return f"certutil did not start: {error}"
    return None if result.returncode == 0 else f"certutil stopped with code {result.returncode & 0xFFFFFFFF:#x}"


def system_roots() -> list[bytes]:
    """Return the DER bytes of all roots that Windows trusts."""
    if sys.platform == "win32":
        return [certificate for certificate, _, _ in ssl.enum_certificates("ROOT")]
    return []


class WindowsTrustStore:
    """The Windows root store. The result of a removal is read back from the store, not only from certutil."""

    def __init__(
        self,
        certutil: Callable[[Sequence[str]], str | None] = run_certutil,
        roots: Callable[[], list[bytes]] = system_roots,
    ) -> None:
        self._certutil = certutil
        self._roots = roots

    def install(self, certificate: bytes) -> str | None:
        with tempfile.TemporaryDirectory(prefix="nms-expeditions-") as directory:
            path = os.path.join(directory, "authority.cer")
            with open(path, "wb") as file:
                file.write(certificate)
            return self._certutil(["-addstore", "-f", "Root", path])

    def remove(self) -> str | None:
        """Remove every authority of this tool, also one that a crash left."""
        try:
            problem = self._remove_all()
        except OSError as error:
            problem = f"the store cannot be read: {error}"
        if problem is None:
            return None
        return (
            f'The certificate "{CA_CERT_NAME}" is possibly still trusted ({problem}).\n'
            f"Open a command prompt as administrator and run:\n  {REMOVE_COMMAND}"
        )

    def _remove_all(self) -> str | None:
        problem: str | None = None
        for _ in range(MAX_REMOVALS):
            if not self._is_installed():
                return None
            problem = self._certutil(["-delstore", "Root", CA_CERT_NAME])
            if problem:
                break
        return (problem or "it is still in the store") if self._is_installed() else None

    def _is_installed(self) -> bool:
        name = CA_CERT_NAME.encode()
        return any(name in certificate for certificate in self._roots())


def system_trust_store() -> TrustStore:
    """Return the trust store that the game uses on this system."""
    return WindowsTrustStore() if is_windows() else NoTrustStore()
