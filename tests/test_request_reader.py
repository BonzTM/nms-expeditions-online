"""Rules for the body of a request that the wire tests cannot show. See specs/0001-release-1-1-3.md."""

from nms_expeditions_online.http_head import parse_request_headers
from nms_expeditions_online.request_reader import content_length


def test_ac11_a_folded_length_is_the_length():
    assert content_length(parse_request_headers([b"Content-Length:", b" 3"])) == 3
