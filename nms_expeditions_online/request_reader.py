"""Read the body of a request of the game."""

import re
from collections.abc import Callable
from email.message import Message
from http import HTTPStatus
from io import BufferedIOBase

from nms_expeditions_online.forwarding import MAX_BODY_SIZE

MAX_LINE = 1024
MAX_TRAILERS = 100


class BadRequestError(Exception):
    """The proxy refuses the request with this status."""

    def __init__(self, status: HTTPStatus, reason: str) -> None:
        super().__init__(reason)
        self.status = status


def _bad(reason: str) -> BadRequestError:
    return BadRequestError(HTTPStatus.BAD_REQUEST, reason)


def _check_size(size: int) -> None:
    if size > MAX_BODY_SIZE:
        raise BadRequestError(HTTPStatus.REQUEST_ENTITY_TOO_LARGE, "the body is larger than 10 MiB")


def is_chunked(headers: Message) -> bool:
    """Report whether the body has chunk framing. Refuse a request whose length is not clear."""
    codings = headers.get_all("Transfer-Encoding", [])
    if not codings:
        return False
    if [coding.strip().lower() for coding in codings] != ["chunked"] or "Content-Length" in headers:
        raise _bad("the length of the body is not clear")
    return True


def content_length(headers: Message) -> int | None:
    """Return the declared length, or None when there is none."""
    values = {value.strip() for value in headers.get_all("Content-Length", [])}
    if not values:
        return None
    value = values.pop()
    if values or not re.fullmatch(r"[0-9]{1,15}", value):
        raise _bad("the Content-Length is not valid")
    return int(value)


def _read_exactly(stream: BufferedIOBase, size: int) -> bytes:
    data = stream.read(size)
    if len(data) != size:
        raise ConnectionError("the game closed the connection in the middle of a request")
    return data


def _read_line(stream: BufferedIOBase) -> bytes:
    line = stream.readline(MAX_LINE)
    if not line.endswith(b"\n"):
        raise _bad("a chunk line is not valid")
    return line.rstrip(b"\r\n")


def _read_chunk_size(stream: BufferedIOBase) -> int:
    size = _read_line(stream).split(b";", 1)[0].strip()
    if not re.fullmatch(rb"[0-9a-fA-F]{1,15}", size):
        raise _bad("a chunk size is not valid")
    return int(size, 16)


def _read_chunks(stream: BufferedIOBase) -> bytes:
    """Read a chunked body and its trailers. The size limit also ends the loop."""
    body = bytearray()
    while size := _read_chunk_size(stream):
        _check_size(len(body) + size)
        body += _read_exactly(stream, size)
        if _read_exactly(stream, 2) != b"\r\n":
            raise _bad("a chunk is longer than its size")
    for _ in range(MAX_TRAILERS):
        if not _read_line(stream):
            return bytes(body)
    raise _bad("too many trailers")


def read_body(headers: Message, stream: BufferedIOBase, before_read: Callable[[], None]) -> bytes | None:
    """Read the body, or return None when the request has none.

    before_read runs after the check of the length and before the first byte.
    """
    if is_chunked(headers):
        before_read()
        return _read_chunks(stream)
    size = content_length(headers)
    if size is None:
        return None
    _check_size(size)
    before_read()
    return _read_exactly(stream, size)
