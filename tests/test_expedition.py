"""Finding and checking expedition files. The criteria are in specs/0001-release-1-1-3.md."""

import json
import os

import pytest

from nms_expeditions_online.expedition import ExpeditionError, json_files, load_expedition, scan


@pytest.mark.parametrize("name", ["SEASON_DATA_CACHE_S22.JSON", "SEASON_DATA_CACHE (1).JSON", "x.json", "y.Json"])
def test_ac6_the_extension_has_no_case(tmp_path, name):
    (tmp_path / name).write_text('{"SeasonId": 3}')
    (tmp_path / "notes.txt").write_text('{"SeasonId": 4}')
    (tmp_path / "folder.json").mkdir()
    found = scan(json_files(tmp_path))
    assert [(e.path.name, e.season_id) for e in found.valid] == [(name, 3)]
    assert found.refused == []


def test_ac7_a_byte_order_mark_is_accepted_and_not_sent(tmp_path):
    path = tmp_path / "x.json"
    path.write_bytes(b'\xef\xbb\xbf{"SeasonId": 3, "Hash": 9007199254740995, "Name": "\xc3\xa9"}')
    expedition = load_expedition(path)
    assert json.loads(expedition.body) == {"SeasonId": 3, "Hash": 9007199254740995, "Name": "é"}
    assert (expedition.season_hash, expedition.start_time, expedition.end_time) == (9007199254740995, 0, 0)
    assert expedition.body.startswith(b'{"SeasonId":3,')


@pytest.mark.parametrize(
    ("content", "reason"),
    [
        (b"<html>", "not valid JSON"),
        (b"", "not valid JSON"),
        (b"\xff\xfe{", "not valid JSON"),
        (b"[" * 200_000, "not valid JSON"),
        (b'{"SeasonId": 1, "x": NaN}', "not valid JSON"),
        (b"[1]", "not an object"),
        (b"{}", "no integer SeasonId"),
        (b'{"SeasonId": "3"}', "no integer SeasonId"),
        (b'{"SeasonId": 3.0}', "no integer SeasonId"),
        (b'{"SeasonId": true}', "no integer SeasonId"),
        (b'{"SeasonId": null}', "no integer SeasonId"),
        (b" " * (10 * 1024 * 1024 + 1), "larger than 10 MiB"),
    ],
    ids="html empty utf16 deep nan list none text float bool null large".split(),
)
def test_ac7_another_file_is_refused_with_a_reason(tmp_path, content, reason):
    path = tmp_path / "x.json"
    path.write_bytes(content)
    with pytest.raises(ExpeditionError, match=reason):
        load_expedition(path)
    found = scan(json_files(tmp_path))
    assert found.valid == [] and reason in found.refused[0][1]


def test_ac7_a_missing_path_and_a_directory_have_a_reason(tmp_path):
    with pytest.raises(ExpeditionError, match="does not exist"):
        load_expedition(tmp_path / "missing.json")
    with pytest.raises(ExpeditionError, match="not a file"):
        load_expedition(tmp_path)


@pytest.mark.skipif(not hasattr(os, "mkfifo"), reason="needs a FIFO")
def test_ac7_a_pipe_does_not_block_the_menu(tmp_path):
    os.mkfifo(tmp_path / "x.json")
    assert "not a file" in scan(json_files(tmp_path)).refused[0][1]
