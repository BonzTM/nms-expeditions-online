"""DNS over UDP that bypasses the hosts file and the system resolver."""

import secrets
import socket
import struct
import time
from collections.abc import Sequence

from nms_expeditions_online.game_hosts import NMS_HOSTNAMES

NAMESERVERS = (("8.8.8.8", 53), ("1.1.1.1", 53))
QUERY_TIMEOUT = 2.0
# The whole start must stop within 15 seconds when no server answers.
TOTAL_TIMEOUT = 12.0
# Each server gets a second query, because UDP can lose a packet.
ROUNDS = 2

TYPE_A = 1
CLASS_IN = 1
# The proxy listens here. With such an address it would forward each request to itself.
OWN_ADDRESSES = ("0.0.0.0", "127.0.0.1")


class ResolveError(Exception):
    """No DNS server gave an address for a game server."""


def _encode_name(hostname: str) -> bytes:
    labels = [label.encode("ascii") for label in hostname.split(".")]
    return b"".join(bytes([len(label)]) + label for label in labels) + b"\x00"


def build_query(hostname: str, query_id: int) -> bytes:
    """Build a recursive query for the A records of a name."""
    header = struct.pack("!HHHHHH", query_id, 0x0100, 1, 0, 0, 0)
    return header + _encode_name(hostname) + struct.pack("!HH", TYPE_A, CLASS_IN)


def is_reply_to(query: bytes, data: bytes) -> bool:
    """Report whether data is a response with the ID and the question of the query."""
    if len(data) < len(query) or data[:2] != query[:2]:
        return False
    flags, questions = struct.unpack("!HH", data[2:6])
    is_standard_response = flags & 0xF800 == 0x8000
    return is_standard_response and questions == 1 and data[12 : len(query)].lower() == query[12:].lower()


def _skip_name(data: bytes, position: int) -> int:
    """Return the position after a name. Each step moves forward, so the end of the data ends the loop."""
    while position < len(data):
        length = data[position]
        if length == 0:
            return position + 1
        if length & 0xC0 == 0xC0:
            return position + 2
        position += 1 + length
    return position


def first_address(query: bytes, data: bytes) -> str | None:
    """Return the first usable A record of a reply. Other records, such as CNAME, are skipped."""
    flags, _, answers = struct.unpack("!HHH", data[2:8])
    if flags & 0x000F:
        return None
    position = len(query)
    for _ in range(answers):
        position = _skip_name(data, position)
        if position + 10 > len(data):
            return None
        kind, family, _, size = struct.unpack("!HHIH", data[position : position + 10])
        position += 10
        value = data[position : position + size]
        if kind == TYPE_A and family == CLASS_IN and len(value) == size == 4:
            address = socket.inet_ntoa(value)
            if address not in OWN_ADDRESSES:
                return address
        position += size
    return None


def query_server(hostname: str, server: tuple[str, int], timeout: float) -> str | None:
    """Ask one server for an address. Return None when it gives none within the timeout.

    The socket is connected, so the system drops a packet from another source.
    """
    deadline = time.monotonic() + timeout
    query = build_query(hostname, secrets.randbelow(0x10000))
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
            sock.connect(server)
            sock.send(query)
            while (remaining := deadline - time.monotonic()) > 0:
                sock.settimeout(remaining)
                data = sock.recv(4096)
                if is_reply_to(query, data):
                    return first_address(query, data)
    except OSError:
        pass
    return None


def resolve_all(
    nameservers: Sequence[tuple[str, int]] = NAMESERVERS,
    *,
    query_timeout: float = QUERY_TIMEOUT,
    total_timeout: float = TOTAL_TIMEOUT,
) -> dict[str, str]:
    """Resolve all game servers within the total timeout, or raise ResolveError."""
    deadline = time.monotonic() + total_timeout
    result = {}
    for hostname in NMS_HOSTNAMES:
        for server in tuple(nameservers) * ROUNDS:
            remaining = deadline - time.monotonic()
            address = query_server(hostname, server, min(query_timeout, remaining)) if remaining > 0 else None
            if address:
                result[hostname] = address
                break
        else:
            names = " and ".join(server[0] for server in nameservers)
            raise ResolveError(
                f"No address for {hostname}. The DNS servers {names} did not give one.\n"
                "Check the internet connection, and allow UDP port 53 to these servers in the firewall or VPN."
            )
    return result
