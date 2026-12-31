"""Starts the proxy for the wire tests. Only this file knows the classes of the program."""

import ssl

from nms_expeditions_online.expedition import load_expedition
from nms_expeditions_online.game_hosts import NMS_HOSTNAMES
from nms_expeditions_online.proxy_server import ProxyServer


class RunningProxy:
    """A started proxy on a free port that uses the fake upstream."""

    def __init__(self, upstream, expedition_path, upstream_context=None, **options):
        if upstream_context != "default of the program":
            options["upstream_context"] = upstream_context or ssl.create_default_context(cafile=upstream.ca_path)
        self.server = ProxyServer(
            load_expedition(expedition_path),
            port=0,
            resolve=lambda: dict.fromkeys(NMS_HOSTNAMES, "127.0.0.1"),
            upstream_port=upstream.port,
            **options,
        )
        self.server.start()
        self.port = self.server.port

    def client_context(self):
        """Trust only the certificate of this proxy, with the strict checks of Python 3.13."""
        context = ssl.create_default_context(cadata=self.server.authority.pem())
        context.verify_flags |= ssl.VERIFY_X509_STRICT
        return context

    def stop(self):
        self.server.stop()
