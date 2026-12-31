"""Limits of the login patch that the wire does not show. The criteria are in specs/0001-release-1-1-3.md."""

import gzip
import tracemalloc

import pytest

from nms_expeditions_online.interception import PatchError, decode_content


def test_ac10_a_small_answer_cannot_fill_the_memory():
    bomb = gzip.compress(bytes(200 * 1024 * 1024))
    assert len(bomb) < 1024 * 1024
    tracemalloc.start()
    try:
        with pytest.raises(PatchError, match="larger than 10 MiB"):
            decode_content(bomb, "gzip")
        assert tracemalloc.get_traced_memory()[1] < 40 * 1024 * 1024
    finally:
        tracemalloc.stop()
