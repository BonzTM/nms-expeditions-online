"""Read a request of the game."""

import re
from collections.abc import Callable
from http import HTTPStatus
from io import BufferedIOBase

from nms_expeditions_online.forwarding import MAX_BODY_SIZE, Request
from nms_expeditions_online.http_head import (
    HeadError,
    Headers,
    HeadTooLargeError,
    parse_request_headers,
    parse_request_line,
    read_head,
    values,
)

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


def is_chunked(headers: Headers) -> bool:
    """Report whether the body has chunk framing. Refuse a request whose length is not clear."""
    codings = values(headers, "transfer-encoding")
    if not codings:
        return False
    if [coding.lower() for coding in codings] != ["chunked"] or values(headers, "content-length"):
        raise _bad("the length of the body is not clear")
    return True


def content_length(headers: Headers) -> int | None:
    """Return the declared length, or None when there is none."""
    lengths = set(values(headers, "content-length"))
    if not lengths:
        return None
    value = lengths.pop()
    if lengths or not re.fullmatch(r"[0-9]{1,15}", value):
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


def _read_body(headers: Headers, stream: BufferedIOBase, before_read: Callable[[], None]) -> bytes:
    """Read the body. before_read runs after the check of the length and before the first byte."""
    if is_chunked(headers):
        before_read()
        return _read_chunks(stream)
    size = content_length(headers)
    if size is None:
        return b""
    _check_size(size)
    before_read()
    return _read_exactly(stream, size)


def wants_close(headers: Headers, version: tuple[int, int]) -> bool:
    """Report whether the connection ends after the answer."""
    options = {option.strip().lower() for value in values(headers, "connection") for option in value.split(",")}
    return "close" in options or (version < (1, 1) and "keep-alive" not in options)


def read_request(stream: BufferedIOBase, send_continue: Callable[[], None]) -> tuple[Request, bool] | None:
    """Read one request and whether the connection ends after it. Return None when the game closed the connection.

    Raise BadRequestError for a request that the proxy refuses.
    """
    try:
        lines = read_head(stream, skip_empty_line=True)
        if lines is None:
            return None
        method, target, version = parse_request_line(lines[0] if lines else b"")
        if version[0] != 1:
            raise BadRequestError(HTTPStatus.HTTP_VERSION_NOT_SUPPORTED, "only HTTP/1 is supported")
        headers = parse_request_headers(lines[1:])
    except HeadTooLargeError as error:
        raise BadRequestError(HTTPStatus.REQUEST_HEADER_FIELDS_TOO_LARGE, str(error)) from error
    except HeadError as error:
        raise _bad(str(error)) from error
    waits = version >= (1, 1) and [v.lower() for v in values(headers, "expect")] == ["100-continue"]
    body = _read_body(headers, stream, send_continue if waits else lambda: None)
    request = Request(method, target, lines[0], headers, body, chunked=is_chunked(headers))
    return request, wants_close(headers, version)
