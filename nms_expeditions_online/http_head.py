"""Read the head of an HTTP message and keep its lines as they are.

The parsers of the standard library are made for e-mail. They interpret the content type, stop at an unusual line,
limit the number of headers and change white space. A proxy only needs a few fields and forwards the rest.
"""

import re
from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from io import BufferedIOBase

MAX_HEAD_SIZE = 64 * 1024

_REQUEST_LINE = re.compile(rb"([!#$%&'*+.^_`|~0-9A-Za-z-]+) ([^\x00-\x20\x7f]+) HTTP/([0-9])\.([0-9])")
_HEADER = re.compile(rb"([^\x00-\x20\x7f:]+):([^\r\n]*)")
_LOOSE_NAME = re.compile(rb"([^\x00-\x20\x7f:]+)[ \t]*:")


class HeadError(Exception):
    """The head is not valid. The text is the reason."""


class HeadTooLargeError(HeadError):
    """The head is larger than the limit."""


@dataclass(frozen=True)
class Field:
    """One header: its name in lower case and its line. The line includes folded lines, but not the last CRLF."""

    name: str
    line: bytes

    @property
    def value(self) -> str:
        """The value without outer white space. A folded value becomes one line."""
        return re.sub(r"\r\n[ \t]+", " ", self.line.split(b":", 1)[-1].decode("latin-1")).strip(" \t")


Headers = tuple[Field, ...]


def field(name: str, value: str) -> Field:
    """Create a header of the proxy itself."""
    return Field(name.lower(), f"{name}: {value}".encode("latin-1"))


def values(headers: Headers, name: str) -> list[str]:
    """Return the value of each header with this name, which is in lower case."""
    return [header.value for header in headers if header.name == name]


def without(headers: Headers, *names: str) -> Headers:
    """Return the headers that have none of these names."""
    return tuple(header for header in headers if header.name not in names)


def join_head(first_line: bytes, headers: Iterable[Field]) -> bytes:
    """Return the bytes of a head with its last empty line."""
    return b"\r\n".join([first_line, *(header.line for header in headers), b"", b""])


def read_head(stream: BufferedIOBase, *, skip_empty_line: bool = False) -> list[bytes] | None:
    """Read lines up to the empty one. Return them without line ends, or None at the end of the stream."""
    lines: list[bytes] = []
    remaining = MAX_HEAD_SIZE
    while line := stream.readline(remaining + 1):
        remaining -= len(line)
        if remaining < 0:
            raise HeadTooLargeError("the headers are larger than 64 KiB")
        if not line.endswith(b"\n"):
            break
        text = line[:-1].removesuffix(b"\r")
        if text:
            lines.append(text)
        elif lines or not skip_empty_line:
            return lines
        else:
            skip_empty_line = False  # some clients send one empty line after a body
    if lines or line:
        raise ConnectionError("the connection ended in the middle of the headers")
    return None


def _unfold(lines: Sequence[bytes]) -> list[bytes]:
    """Join each folded line with the header that it continues."""
    result: list[bytes] = []
    for line in lines:
        if line[:1] in (b" ", b"\t"):
            if not result:
                raise HeadError("the first header line is a continuation")
            result[-1] += b"\r\n" + line
        else:
            result.append(line)
    return result


def parse_request_line(line: bytes) -> tuple[str, str, tuple[int, int]]:
    """Return the method, the target and the version. Only an ASCII space separates them."""
    match = _REQUEST_LINE.fullmatch(line)
    if match is None:
        raise HeadError("the request line is not valid")
    method, target, major, minor = (part.decode("latin-1") for part in match.groups())
    return method, target, (int(major), int(minor))


def parse_request_headers(lines: Sequence[bytes]) -> Headers:
    """Parse the headers of a request. A line that two servers can read in two ways is refused."""
    headers = []
    for line in _unfold(lines):
        match = _HEADER.fullmatch(line.replace(b"\r\n ", b"  ").replace(b"\r\n\t", b"  "))
        if match is None:
            raise HeadError("a header line is not valid")
        headers.append(Field(match[1].decode("latin-1").lower(), line))
    return tuple(headers)


def parse_answer_headers(lines: Sequence[bytes]) -> Headers:
    """Parse the headers of a real server. An unusual line goes to the game as it is, with an empty name."""
    headers = []
    for line in _unfold(lines):
        match = _LOOSE_NAME.match(line)
        headers.append(Field(match[1].decode("latin-1").lower() if match else "", line))
    return tuple(headers)
