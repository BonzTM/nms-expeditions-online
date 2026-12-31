"""Tests for platform utility functions."""

import os
import subprocess
import sys

import pytest

from nms_expeditions_online.platform_utils import _system32_path, get_hosts_path, is_windows


def test_get_hosts_path_returns_string():
    path = get_hosts_path()
    assert isinstance(path, str)
    assert len(path) > 0


def test_is_windows_returns_bool():
    assert isinstance(is_windows(), bool)


def test_a_changed_systemroot_does_not_move_the_system_programs(monkeypatch):
    before = _system32_path("certutil.exe")
    monkeypatch.setenv("SYSTEMROOT", os.path.join("C:", "evil"))
    assert _system32_path("certutil.exe") == before
    assert "evil" not in before


@pytest.mark.skipif(getattr(os, "geteuid", lambda: 0)() == 0, reason="needs a POSIX user without root rights")
def test_contract_without_root_the_module_exits_with_1():
    result = subprocess.run(
        [sys.executable, "-m", "nms_expeditions_online"], capture_output=True, text=True, timeout=30, input=""
    )
    assert (result.returncode, "must be run as root" in result.stdout) == (1, True)
