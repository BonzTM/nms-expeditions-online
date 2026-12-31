"""The whole program with other paths and ports, for the tests of the menu.

Usage: python -m tests.harness_program CONFIG.json [EXPEDITION]. The menu, the proxy, the signals and the hosts
module are the real ones. The hosts file, the ports, the DNS answer and the trust store belong to the test.
"""

import json
import os
import ssl
import sys
import time
from pathlib import Path

from nms_expeditions_online import app, hosts
from nms_expeditions_online.dns_resolve import ResolveError
from nms_expeditions_online.game_hosts import NMS_HOSTNAMES
from nms_expeditions_online.proxy_server import ProxyServer
from nms_expeditions_online.self_test import run_self_test


class FileTrustStore:
    """Stands in for the Windows root store. A file shows from outside what is trusted."""

    def __init__(self, directory, delay):
        self.delay = delay
        self.path = directory / "trusted.der"
        self.fails = directory / "removal-fails"

    def install(self, certificate):
        self.path.write_bytes(certificate)
        return None

    def remove(self):
        if self.path.exists() and self.fails.exists():
            return "The certificate is still trusted. Run:\n  certutil -delstore Root"
        if self.path.exists():
            time.sleep(self.delay)
        self.path.unlink(missing_ok=True)
        return None


def main():
    config = json.loads(Path(sys.argv[1]).read_text())
    state = Path(config["state"])
    hosts.get_hosts_path = lambda: str(state / "hosts")
    trust_store = FileTrustStore(state, config.get("remove_delay", 0))

    def resolve():
        print("DNS-STARTED", flush=True)
        time.sleep(config.get("dns_delay", 0))
        if config.get("dns_fails"):
            raise ResolveError("No address. Check the internet connection.")
        return dict.fromkeys(NMS_HOSTNAMES, "127.0.0.1")

    def make_proxy(expedition):
        if config.get("construction_fails"):
            raise OSError(28, "No space left on device")
        return ProxyServer(
            expedition,
            port=config["port"],
            crl_port=config["crl_port"],
            resolve=resolve,
            upstream_port=config["upstream_port"],
            upstream_context=ssl.create_default_context(cafile=config["upstream_ca"]),
            trust_store=trust_store,
        )

    def self_test(proxy):
        redirected = {"127.0.0.1"} if config.get("redirected", True) else {"192.0.2.1"}
        return run_self_test(proxy, lookup=lambda _: redirected)

    argument = Path(sys.argv[2]) if len(sys.argv) > 2 else None
    app.App(
        argument, app_dir=state / "app", make_proxy=make_proxy, self_test=self_test, trust_store=trust_store
    ).run()


if __name__ == "__main__":
    os.umask(0o022)
    main()
