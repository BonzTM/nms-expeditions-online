"""Check the running proxy in the way the game uses it."""

import http.client
import socket
import ssl
from collections.abc import Callable
from dataclasses import dataclass, field

from nms_expeditions_online.game_hosts import NMS_HOSTNAMES, STATIC_HOST
from nms_expeditions_online.listeners import LOOPBACK
from nms_expeditions_online.platform_utils import is_windows
from nms_expeditions_online.proxy_server import ProxyServer

# Longer than the proxy waits for the real server before it answers alone.
SEASON_TEST_TIMEOUT = 10.0


@dataclass
class SelfTestResult:
    """Problems stop the game from getting the expedition. Warnings do not."""

    problems: list[str] = field(default_factory=list)
    warnings: list[str] = field(default_factory=list)


def system_addresses(hostname: str) -> set[str]:
    """Resolve a name as the game does, with the hosts file."""
    results = socket.getaddrinfo(hostname, None, socket.AF_INET, socket.SOCK_STREAM)
    return {str(result[4][0]) for result in results}


def check_redirects(lookup: Callable[[str], set[str]]) -> list[str]:
    """Return a problem for each game server that does not lead to this computer."""
    problems = []
    for hostname in NMS_HOSTNAMES:
        try:
            addresses = lookup(hostname)
        except OSError as error:
            problems.append(f"DNS: Cannot resolve {hostname}: {error}")
            continue
        if LOOPBACK not in addresses:
            problems.append(
                f"DNS: {hostname} resolves to {', '.join(sorted(addresses))} instead of {LOOPBACK}\n"
                "  The hosts file redirect is not working.\n"
                "  Try restarting the DNS Client service or rebooting."
            )
    return problems


def _client_context(proxy: ProxyServer) -> ssl.SSLContext:
    """Trust what the game trusts. On Linux the game does not use a store, so trust the certificate of this run."""
    if is_windows():
        return ssl.create_default_context()
    assert proxy.authority is not None
    return ssl.create_default_context(cadata=proxy.authority.pem())


def fetch(port: int, path: str, context: ssl.SSLContext) -> tuple[int, bytes]:
    """Request a path of the static server through the local proxy."""
    connection = http.client.HTTPConnection(STATIC_HOST, timeout=SEASON_TEST_TIMEOUT)
    try:
        with socket.create_connection((LOOPBACK, port), timeout=SEASON_TEST_TIMEOUT) as raw:
            connection.sock = context.wrap_socket(raw, server_hostname=STATIC_HOST)
            connection.request("GET", path, headers={"Connection": "close"})
            response = connection.getresponse()
            return response.status, response.read()
    finally:
        connection.close()


def check_season(proxy: ProxyServer) -> str | None:
    """Request the season as the game does. Return the problem or None."""
    try:
        status, body = fetch(proxy.port, "/season", _client_context(proxy))
    except ssl.SSLCertVerificationError as error:
        return (
            f"CERT VALIDATION FAILED: {error}\n"
            "  The system does not trust the CA certificate of the proxy.\n"
            "  The game will reject connections for the same reason."
        )
    except (OSError, http.client.HTTPException) as error:
        return f"PROXY: /season failed through the local proxy: {type(error).__name__}: {error}"
    if status != 200 or body != proxy.expedition.body:
        return f"PROXY: /season did not return the chosen expedition (status {status})."
    return None


def run_self_test(proxy: ProxyServer, lookup: Callable[[str], set[str]] = system_addresses) -> SelfTestResult:
    """Check the redirects, the expedition and the real servers."""
    result = SelfTestResult(problems=check_redirects(lookup))
    season_problem = check_season(proxy)
    if season_problem:
        result.problems.append(season_problem)
    upstream_problem = proxy.check_upstream()
    if upstream_problem:
        result.warnings.append(f"The real servers do not answer: {upstream_problem}")
    return result
