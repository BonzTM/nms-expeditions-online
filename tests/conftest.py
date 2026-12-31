import json

import pytest

from tests.fake_upstream import FakeUpstream
from tests.launcher import RunningProxy

EXPEDITION = {
    "SeasonId": 7,
    "Hash": 9007199254740995,
    "StartTimeUTC": 1000,
    "EndTimeUTC": 2000,
    "Description": "Test é",
}


@pytest.fixture
def expedition_path(tmp_path):
    path = tmp_path / "expedition.json"
    path.write_text(json.dumps(EXPEDITION), encoding="utf-8")
    return path


@pytest.fixture
def upstream(tmp_path):
    server = FakeUpstream(tmp_path)
    yield server
    server.close()


@pytest.fixture
def proxy(upstream, expedition_path):
    running = RunningProxy(upstream, expedition_path)
    yield running
    running.stop()
