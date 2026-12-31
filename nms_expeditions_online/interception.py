"""Decide what the game receives in place of the real answer."""

import json
import zlib

from nms_expeditions_online.console import log
from nms_expeditions_online.expedition import Expedition
from nms_expeditions_online.forwarding import (
    MAX_BODY_SIZE,
    Request,
    Response,
    Upstream,
    UpstreamError,
    frame,
    with_json_body,
)
from nms_expeditions_online.game_hosts import AUTH_HOST, STATIC_HOST
from nms_expeditions_online.http_head import values

# The game must not wait long for an answer that the proxy replaces anyway.
SEASON_TIMEOUT = 5.0


class PatchError(Exception):
    """The login answer cannot be changed. The text is the reason."""


def _inflate(data: bytes, window_bits: int) -> bytes:
    """Decompress all members of the data, but never more than the size limit."""
    result = b""
    while data:
        member = zlib.decompressobj(window_bits)
        result += member.decompress(data, MAX_BODY_SIZE + 1 - len(result))
        if len(result) > MAX_BODY_SIZE:
            raise PatchError("the decompressed answer is larger than 10 MiB")
        if not member.eof:
            raise PatchError("the compressed answer is incomplete")
        data = member.unused_data
    return result


def decode_content(body: bytes, encoding: str) -> bytes:
    """Undo the content encoding. Some servers send deflate without the zlib header."""
    name = encoding.strip().lower()
    try:
        if name in ("", "identity"):
            return body
        if name in ("gzip", "x-gzip"):
            return _inflate(body, 16 + zlib.MAX_WBITS)
        if name == "deflate":
            has_zlib_header = len(body) >= 2 and body[0] & 0x0F == 8 and (body[0] << 8 | body[1]) % 31 == 0
            return _inflate(body, zlib.MAX_WBITS if has_zlib_header else -zlib.MAX_WBITS)
    except zlib.error as error:
        raise PatchError(f"the compressed answer is damaged ({error})") from error
    raise PatchError("its content encoding is not supported")  # no header value on the console


def patch_login(body: bytes, expedition: Expedition) -> tuple[bytes, object]:
    """Set the season of a login answer. Return the new body and the old season."""
    try:
        login = json.loads(body)
    except (ValueError, RecursionError) as error:
        raise PatchError("it is not valid JSON") from error
    settings = login.get("settings") if isinstance(login, dict) else None
    season = settings.get("seasonData") if isinstance(settings, dict) else None
    if not isinstance(season, dict) or not season:
        raise PatchError("it has no settings.seasonData")
    old = season.get("currentSeason")
    season.update(
        {
            "currentSeason": expedition.season_id,
            "Hash": expedition.season_hash,
            "StartDate": expedition.start_time,
            "EndDate": expedition.end_time,
            "nextSeason": 0,
            "nextStartDate": 0,
        }
    )
    return json.dumps(login, separators=(",", ":")).encode("utf-8"), old


def _answer_season(request: Request, upstream: Upstream, expedition: Expedition) -> Response:
    """Answer with the expedition. The real server only adds its headers, so it may fail."""
    try:
        real = upstream.send(STATIC_HOST, request, SEASON_TIMEOUT)
    except UpstreamError as error:
        log(f"[WARN] /season: the real server failed ({error}). The proxy answers alone.")
        real = Response(200, "OK", (), b"")
    log(f"[INTERCEPTED] /season -> custom expedition (SeasonId={expedition.season_id})")
    return with_json_body(request.method, real, expedition.body)


def _answer_login(request: Request, upstream: Upstream, expedition: Expedition) -> Response:
    """Answer with the patched login, or with the original one and a warning."""
    real = upstream.send(AUTH_HOST, request)
    if request.method == "HEAD":
        return frame(request.method, real)
    encoding = ",".join(values(real.headers, "content-encoding"))
    try:
        body, old = patch_login(decode_content(real.body, encoding), expedition)
    except PatchError as error:
        log(f"[WARN] The login answer (status {real.status}) is not changed: {error}.")
        return frame(request.method, real)
    log(f"[INTERCEPTED] Auth (currentSeason: {old} -> {expedition.season_id})")
    return with_json_body(request.method, real, body)


def answer(host: str, request: Request, upstream: Upstream, expedition: Expedition) -> Response:
    """Return the answer for one request. Raise UpstreamError when the real server is necessary and fails."""
    if host == STATIC_HOST and request.path == "/season":
        return _answer_season(request, upstream, expedition)
    if host == AUTH_HOST and request.path == "/Steam":
        return _answer_login(request, upstream, expedition)
    return frame(request.method, upstream.send(host, request))
