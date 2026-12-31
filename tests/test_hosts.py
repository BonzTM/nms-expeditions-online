"""Tests for the hosts file management module.

The criteria (AC-n) are in specs/0001-release-1-1-3.md.
"""

import errno
import os
import stat
import tempfile

import pytest

from nms_expeditions_online import hosts
from nms_expeditions_online.hosts import (
    HOSTS_ENTRIES,
    SENTINEL_END,
    SENTINEL_START,
    install,
    is_installed,
    uninstall,
)

posix_only = pytest.mark.skipif(os.name == "nt", reason="POSIX mode bits, owners and rename semantics")

BLOCK = "\n".join([SENTINEL_START, *HOSTS_ENTRIES, SENTINEL_END]).encode()
USER = b"127.0.0.1 localhost\n"
AFTER = b"10.0.0.5 nas\n"


def _patch_hosts(monkeypatch, tmp_path, content=b""):
    """Create a temporary hosts file and patch the module to use it."""
    hosts_file = tmp_path / "hosts"
    hosts_file.write_bytes(content.encode() if isinstance(content, str) else content)
    hosts_file.chmod(0o644)
    _use_path(monkeypatch, hosts_file)
    return hosts_file


def _use_path(monkeypatch, path):
    monkeypatch.setattr("nms_expeditions_online.hosts.get_hosts_path", lambda: str(path))
    # Disable DNS cache flushing during tests
    monkeypatch.setattr("nms_expeditions_online.hosts._flush_dns_cache", lambda: None)


def _mode(path):
    return stat.S_IMODE(path.stat().st_mode)


def _raise(code):
    def fail(*args, **kwargs):
        raise OSError(code, os.strerror(code))

    return fail


def test_is_installed_false(monkeypatch, tmp_path):
    _patch_hosts(monkeypatch, tmp_path, "127.0.0.1 localhost\n")
    assert is_installed() is False


def test_is_installed_true(monkeypatch, tmp_path):
    _patch_hosts(monkeypatch, tmp_path, USER + BLOCK + b"\n")
    assert is_installed() is True


def test_install_adds_entries(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, "127.0.0.1 localhost\n")
    err = install()
    assert err is None
    content = hosts_file.read_text()
    assert SENTINEL_START in content
    assert SENTINEL_END in content
    for entry in HOSTS_ENTRIES:
        assert entry in content


def test_install_idempotent(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, "127.0.0.1 localhost\n")
    install()
    content_after_first = hosts_file.read_text()
    install()  # second install should be a no-op
    assert hosts_file.read_text() == content_after_first


def test_uninstall_removes_entries(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, "127.0.0.1 localhost\n")
    install()
    assert is_installed() is True
    err = uninstall()
    assert err is None
    assert is_installed() is False
    content = hosts_file.read_text()
    assert SENTINEL_START not in content
    assert SENTINEL_END not in content
    assert "127.0.0.1 localhost" in content


def test_uninstall_when_not_installed(monkeypatch, tmp_path):
    _patch_hosts(monkeypatch, tmp_path, "127.0.0.1 localhost\n")
    err = uninstall()
    assert err is None  # should be a no-op, not an error


def test_install_adds_newline_if_missing(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, "127.0.0.1 localhost")  # no trailing newline
    install()
    content = hosts_file.read_text()
    # Should not have the sentinel jammed onto the localhost line
    assert "localhost\n" in content


def test_roundtrip_preserves_existing_content(monkeypatch, tmp_path):
    original = "127.0.0.1 localhost\n::1 localhost\n"
    hosts_file = _patch_hosts(monkeypatch, tmp_path, original)
    install()
    uninstall()
    content = hosts_file.read_text()
    # Original lines should be preserved
    assert "127.0.0.1 localhost" in content
    assert "::1 localhost" in content


# --- AC-1: every byte outside the block, the mode, the owner and a symlink stay ---


@pytest.mark.parametrize(
    "original",
    [
        pytest.param(USER, id="lf"),
        pytest.param(b"127.0.0.1 localhost\r\n::1 localhost\r\n", id="crlf"),
        pytest.param(b"127.0.0.1 localhost\r\n::1 localhost", id="crlf-no-final-newline"),
        pytest.param(b"127.0.0.1 localhost\n::1 localhost", id="lf-no-final-newline"),
        pytest.param(b"127.0.0.1 localhost", id="one-line-no-newline"),
        pytest.param(b"# caf\xe9 \xff\x81\n" + USER, id="not-utf8"),
        pytest.param(b"\xef\xbb\xbf# bom\r\n", id="utf8-bom"),
        pytest.param(USER + b"\n\n\n", id="trailing-blank-lines"),
        pytest.param(b"", id="empty"),
        pytest.param(b"\n", id="one-newline"),
        pytest.param(b"# a\r\n# b\n# c\r\n# d\r", id="mixed-endings"),
    ],
)
def test_ac1_install_then_uninstall_restores_every_byte(monkeypatch, tmp_path, original):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, original)
    assert install() is None
    assert is_installed() is True
    assert uninstall() is None
    assert hosts_file.read_bytes() == original


@pytest.mark.parametrize(
    ("original", "expected"),
    [
        pytest.param(USER, USER + BLOCK + b"\n", id="lf"),
        pytest.param(b"# x\r\n", b"# x\r\n" + BLOCK.replace(b"\n", b"\r\n") + b"\r\n", id="crlf"),
        pytest.param(b"# x\n# y", b"# x\n# y\n" + BLOCK, id="lf-no-final-newline"),
        pytest.param(
            b"# x\r\n# y", b"# x\r\n# y\r\n" + BLOCK.replace(b"\n", b"\r\n"), id="crlf-no-final-newline"
        ),
    ],
)
def test_ac1_install_writes_the_exact_block(monkeypatch, tmp_path, original, expected):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, original)
    assert install() is None
    assert hosts_file.read_bytes() == expected


@pytest.mark.parametrize("after", [AFTER, b"\n\n# end\n\n", b"10.0.0.5 nas"])
def test_ac1_uninstall_keeps_lines_after_the_block(monkeypatch, tmp_path, after):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER + BLOCK + b"\n" + after)
    assert uninstall() is None
    assert hosts_file.read_bytes() == USER + after


JOINED = b"10.0.0.9 pc\n"


@pytest.mark.parametrize("newline", [b"\n", b"\r\n"], ids=["lf", "crlf"])
@pytest.mark.parametrize("more", [b"", b"10.0.0.8 tv\n"], ids=["one-line", "two-lines"])
@pytest.mark.parametrize("reinstall", [False, True])
def test_ac1_line_appended_after_the_end_marker_is_kept(monkeypatch, tmp_path, newline, more, reinstall):
    original = b"# a" + newline + b"127.0.0.1 localhost"
    hosts_file = _patch_hosts(monkeypatch, tmp_path, original)
    assert install() is None
    with open(hosts_file, "ab") as f:  # echo "10.0.0.9 pc" >> hosts
        f.write(JOINED + more)
    assert is_installed() is True
    if reinstall:
        assert install() is None
        block = BLOCK.replace(b"\n", newline)
        assert hosts_file.read_bytes() == original + newline + block + newline + JOINED + more
    assert uninstall() is None
    assert hosts_file.read_bytes() == original + newline + JOINED + more


def test_ac1_repair_of_an_incomplete_block_keeps_the_line_after_the_end_marker(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER + START_LINE + END_LINE.strip() + JOINED)
    assert is_installed() is False
    assert install() is None
    assert hosts_file.read_bytes() == USER + BLOCK + b"\n" + JOINED


@posix_only
@pytest.mark.parametrize("mode", [0o644, 0o664, 0o444, 0o640, 0o400])
def test_ac1_mode_is_unchanged_after_install_and_after_uninstall(monkeypatch, tmp_path, mode):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    hosts_file.chmod(mode)
    assert install() is None
    assert _mode(hosts_file) == mode
    assert uninstall() is None
    assert _mode(hosts_file) == mode


@posix_only
def test_ac1_group_is_unchanged(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    other_groups = [gid for gid in os.getgroups() if gid != hosts_file.stat().st_gid]
    if not other_groups:
        pytest.skip("the user has only one group")
    os.chown(hosts_file, -1, other_groups[0])
    assert install() is None
    assert hosts_file.stat().st_gid == other_groups[0]
    assert uninstall() is None
    assert hosts_file.stat().st_gid == other_groups[0]


@posix_only
def test_ac1_owner_and_group_are_both_set_on_the_new_file(monkeypatch, tmp_path):
    # Only root can give a file to another user, so record the request.
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    calls = []
    monkeypatch.setattr(os, "fchown", lambda fd, uid, gid: calls.append((uid, gid)))
    info = hosts_file.stat()
    assert install() is None
    assert calls == [(info.st_uid, info.st_gid)]


@pytest.mark.skipif(not hasattr(os, "setxattr"), reason="no extended attributes on this platform")
def test_ac1_extended_attributes_are_unchanged(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    try:
        os.setxattr(hosts_file, "user.nms_test", b"keep")
    except OSError as e:
        if e.errno != errno.ENOTSUP:
            raise
        pytest.skip("the filesystem has no user attributes")
    assert install() is None
    assert os.getxattr(hosts_file, "user.nms_test") == b"keep"
    assert uninstall() is None
    assert os.getxattr(hosts_file, "user.nms_test") == b"keep"


@posix_only
def test_ac1_swapped_temp_name_does_not_touch_another_file(monkeypatch, tmp_path):
    _patch_hosts(monkeypatch, tmp_path, USER)
    victim = tmp_path / "victim"
    victim.write_bytes(b"secret")
    victim.chmod(0o640)
    os.utime(victim, (1, 1))
    real_mkstemp = tempfile.mkstemp

    def swapped_mkstemp(**kwargs):
        fd, name = real_mkstemp(**kwargs)
        os.unlink(name)
        os.symlink(victim, name)
        return fd, name

    monkeypatch.setattr(tempfile, "mkstemp", swapped_mkstemp)
    install()
    assert (_mode(victim), victim.stat().st_mtime, victim.read_bytes()) == (0o640, 1, b"secret")


@posix_only
def test_ac1_symlink_stays_a_symlink(monkeypatch, tmp_path):
    target_dir = tmp_path / "elsewhere"
    target_dir.mkdir()
    target = target_dir / "real_hosts"
    target.write_bytes(USER)
    link = tmp_path / "hosts"
    link.symlink_to("elsewhere/real_hosts")
    _use_path(monkeypatch, link)

    assert install() is None
    assert os.readlink(link) == "elsewhere/real_hosts"
    assert target.read_bytes() == USER + BLOCK + b"\n"
    assert uninstall() is None
    assert os.readlink(link) == "elsewhere/real_hosts"
    assert target.read_bytes() == USER


@posix_only
def test_ac1_new_content_is_synced_before_the_replace(monkeypatch, tmp_path):
    _patch_hosts(monkeypatch, tmp_path, USER)
    calls = []
    real_fsync, real_replace = os.fsync, os.replace
    monkeypatch.setattr(os, "fsync", lambda fd: (calls.append(("fsync", os.fstat(fd).st_size)), real_fsync(fd)))
    monkeypatch.setattr(os, "replace", lambda src, dst: (calls.append(("replace", None)), real_replace(src, dst)))
    assert install() is None
    assert calls == [("fsync", len(USER + BLOCK + b"\n")), ("replace", None)]


@posix_only
def test_ac1_a_change_has_a_new_time_so_that_dns_caches_see_it(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    os.utime(hosts_file, (1, 1))
    assert install() is None
    assert hosts_file.stat().st_mtime > 1


def test_ac1_content_written_in_place_is_synced(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, b"")
    monkeypatch.setattr(hosts, "is_windows", lambda: True)
    synced = []
    real_fsync = os.fsync
    monkeypatch.setattr(os, "fsync", lambda fd: (synced.append(os.fstat(fd).st_size), real_fsync(fd)))
    assert install() is None
    assert synced == [hosts_file.stat().st_size]


def test_ac1_windows_writes_into_the_same_file_to_keep_its_acl(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, b"# x\r\n")
    monkeypatch.setattr(hosts, "is_windows", lambda: True)
    inode = hosts_file.stat().st_ino
    assert install() is None
    assert is_installed() is True
    assert uninstall() is None
    assert hosts_file.stat().st_ino == inode
    assert hosts_file.read_bytes() == b"# x\r\n"


# --- AC-2: a hosts file that only root can read is repaired ---


@posix_only
@pytest.mark.parametrize("action", ["install", "uninstall", "ensure_readable"])
@pytest.mark.parametrize("content", [USER, USER + BLOCK + b"\n"], ids=["not-installed", "installed"])
def test_ac2_mode_0600_becomes_0644(monkeypatch, tmp_path, action, content):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, content)
    hosts_file.chmod(0o600)
    assert getattr(hosts, action)() is None
    assert _mode(hosts_file) == 0o644


@posix_only
@pytest.mark.parametrize("mode", [0o664, 0o640, 0o400])
def test_ac2_ensure_readable_keeps_content_and_any_other_mode(monkeypatch, tmp_path, mode):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    hosts_file.chmod(mode)
    assert hosts.ensure_readable() is None
    assert _mode(hosts_file) == mode
    assert hosts_file.read_bytes() == USER


@posix_only
def test_ac2_ensure_readable_does_nothing_on_windows(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    hosts_file.chmod(0o600)
    monkeypatch.setattr(hosts, "is_windows", lambda: True)
    assert hosts.ensure_readable() is None
    assert _mode(hosts_file) == 0o600


# --- AC-3: damaged markers change nothing and are named ---

START_LINE = SENTINEL_START.encode() + b"\n"
END_LINE = SENTINEL_END.encode() + b"\n"
ENTRIES = "\n".join(HOSTS_ENTRIES).encode() + b"\n"


@pytest.mark.parametrize("action", ["install", "uninstall"])
@pytest.mark.parametrize(
    ("content", "problem"),
    [
        pytest.param(START_LINE + ENTRIES, "END marker is missing", id="end-missing"),
        pytest.param(ENTRIES + END_LINE, "START marker is missing", id="start-missing"),
        pytest.param(START_LINE + START_LINE + ENTRIES + END_LINE, "START marker is repeated", id="start-repeated"),
        pytest.param(START_LINE + ENTRIES + END_LINE + END_LINE, "END marker is repeated", id="end-repeated"),
        pytest.param((START_LINE + ENTRIES + END_LINE) * 2, "START marker is repeated", id="block-repeated"),
        pytest.param(END_LINE + ENTRIES + START_LINE, "END marker is before the START marker", id="misordered"),
        pytest.param(b"#x" + START_LINE + ENTRIES + END_LINE, "START marker was edited", id="start-edited"),
        pytest.param(START_LINE + ENTRIES + b"x" + END_LINE, "END marker was edited", id="end-edited"),
        pytest.param(START_LINE + ENTRIES + END_LINE.strip() + END_LINE, "END marker was edited", id="end-twice"),
        pytest.param(
            START_LINE.strip() + b"10.0.0.9 pc\n" + ENTRIES + END_LINE, "START marker was edited", id="start-joined"
        ),
        pytest.param(
            (START_LINE + ENTRIES + END_LINE).replace(b"# NMS", b"#NMS"), "START marker was edited", id="both-edited"
        ),
    ],
)
def test_ac3_damaged_markers_change_nothing_and_are_named(monkeypatch, tmp_path, action, content, problem):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER + content + AFTER)
    before = hosts_file.stat()
    err = getattr(hosts, action)()
    assert err is not None and problem in err
    assert "Keep any text of your own" in err
    assert hosts_file.read_bytes() == USER + content + AFTER
    assert (hosts_file.stat().st_ino, hosts_file.stat().st_mtime_ns) == (before.st_ino, before.st_mtime_ns)
    assert is_installed() is False


# --- AC-4: installed means four active redirects in a valid block ---


@pytest.mark.parametrize(
    "inside",
    [
        pytest.param(b"", id="empty-block"),
        pytest.param(b"127.0.0.1 test\n", id="other-host"),
        pytest.param(ENTRIES.replace(b"127", b"#127", 1), id="one-commented-out"),
        pytest.param(ENTRIES.replace(b"127.0.0.1", b"10.0.0.1", 1), id="one-other-address"),
        pytest.param(ENTRIES.split(b"\n", 1)[1], id="one-missing"),
    ],
)
def test_ac4_incomplete_block_is_not_installed_and_install_repairs_it(monkeypatch, tmp_path, inside):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER + START_LINE + inside + END_LINE + AFTER)
    assert is_installed() is False
    assert install() is None
    assert is_installed() is True
    assert hosts_file.read_bytes() == USER + BLOCK + b"\n" + AFTER


def test_ac4_redirects_outside_the_block_do_not_count_as_installed(monkeypatch, tmp_path):
    _patch_hosts(monkeypatch, tmp_path, ENTRIES + START_LINE + END_LINE)
    assert is_installed() is False


def test_ac4_active_redirects_are_recognized_in_other_spelling(monkeypatch, tmp_path):
    names = b" ".join(entry.split()[1].encode().upper() for entry in HOSTS_ENTRIES)
    _patch_hosts(monkeypatch, tmp_path, START_LINE + b"\t127.0.0.1\t" + names + b" # note\n" + END_LINE)
    assert is_installed() is True


def test_ac4_install_works_with_non_utf8_content_and_is_detected(monkeypatch, tmp_path):
    _patch_hosts(monkeypatch, tmp_path, b"# \xe9\x81\n" + BLOCK + b"\n")
    assert is_installed() is True


@pytest.mark.parametrize("content", [ENTRIES, ENTRIES + BLOCK + b"\n"], ids=["no-markers", "block-and-copy"])
def test_ac4_uninstall_reports_redirects_that_remain(monkeypatch, tmp_path, content):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, content)
    err = uninstall()
    assert err is not None and "merged-nms-auth.nomanssky.com" in err
    assert hosts_file.read_bytes() == ENTRIES


def test_ac4_uninstall_reads_the_file_again(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER + BLOCK + b"\n")
    # Another program puts the entries back as soon as the block is gone.
    monkeypatch.setattr(hosts, "_flush_dns_cache", lambda: hosts_file.write_bytes(USER + ENTRIES))
    err = uninstall()
    assert err is not None and "merged-nms-auth.nomanssky.com" in err


@pytest.mark.parametrize(
    ("content", "expected"),
    [
        (USER, False),
        (USER + ENTRIES.splitlines(keepends=True)[3], True),
        (START_LINE + ENTRIES, True),
        (b"# " + ENTRIES.splitlines(keepends=True)[0], False),
        (b"127.0.0.1 xmerged-nms-auth.nomanssky.com\n", False),
    ],
    ids=["none", "one", "damaged-block", "comment", "other-name"],
)
def test_ac4_has_leftover_redirects(monkeypatch, tmp_path, content, expected):
    _patch_hosts(monkeypatch, tmp_path, content)
    assert hosts.has_leftover_redirects() is expected


# --- AC-5: a file that cannot be changed gives a message and stays as it was ---


@pytest.mark.parametrize("action", ["install", "uninstall"])
def test_ac5_missing_file_gives_a_message_and_is_not_created(monkeypatch, tmp_path, action):
    _use_path(monkeypatch, tmp_path / "hosts")
    err = getattr(hosts, action)()
    assert err is not None and "does not exist" in err
    assert list(tmp_path.iterdir()) == []


@posix_only
def test_ac5_missing_file_gives_a_message_on_run(monkeypatch, tmp_path):
    _use_path(monkeypatch, tmp_path / "hosts")
    err = hosts.ensure_readable()
    assert err is not None and "does not exist" in err


def test_ac5_missing_file_is_not_installed(monkeypatch, tmp_path):
    _use_path(monkeypatch, tmp_path / "hosts")
    assert is_installed() is False
    assert hosts.has_leftover_redirects() is False


@pytest.mark.parametrize(
    ("code", "text"),
    [
        (errno.EROFS, "read-only filesystem"),
        (errno.EBUSY, "is busy"),
        (errno.EPERM, "Permission denied"),
        (errno.EIO, os.strerror(errno.EIO)),
    ],
    ids=["read-only", "busy", "not-permitted", "io-error"],
)
@pytest.mark.parametrize("action", ["install", "uninstall"])
def test_ac5_failed_write_gives_a_message_and_changes_nothing(monkeypatch, tmp_path, action, code, text):
    content = USER if action == "install" else USER + BLOCK + b"\n"
    hosts_file = _patch_hosts(monkeypatch, tmp_path, content)
    monkeypatch.setattr(os, "replace", _raise(code))
    monkeypatch.setattr(os, "ftruncate", _raise(code))
    monkeypatch.setattr(os, "write", _raise(code))
    err = getattr(hosts, action)()
    assert err is not None and text in err
    assert hosts_file.read_bytes() == content
    assert [p.name for p in tmp_path.iterdir()] == ["hosts"]


@posix_only
def test_ac5_failed_mode_repair_gives_a_message(monkeypatch, tmp_path):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    hosts_file.chmod(0o600)
    monkeypatch.setattr(os, "chmod", _raise(errno.EROFS))
    err = hosts.ensure_readable()
    assert err is not None and "read-only" in err


@pytest.mark.parametrize(
    ("function", "code"),
    [("os.replace", errno.EBUSY), ("os.replace", errno.EXDEV), ("tempfile.mkstemp", errno.EROFS)],
    ids=["mount-point", "other-device", "read-only-directory"],
)
def test_ac5_bind_mounted_file_is_written_in_place(monkeypatch, tmp_path, function, code):
    hosts_file = _patch_hosts(monkeypatch, tmp_path, USER)
    inode = hosts_file.stat().st_ino
    monkeypatch.setattr(function, _raise(code))
    assert install() is None
    assert hosts_file.read_bytes() == USER + BLOCK + b"\n"
    assert uninstall() is None
    assert hosts_file.read_bytes() == USER
    assert hosts_file.stat().st_ino == inode
    assert [p.name for p in tmp_path.iterdir()] == ["hosts"]


def _write_half_then_fail(monkeypatch, failures):
    """Let os.write store half of the data and then fail, for the given number of attempts."""
    real_write = os.write
    left = [failures]

    def write(fd, data):
        if left[0] == 0:
            return real_write(fd, data)
        left[0] -= 1
        real_write(fd, bytes(data)[: len(data) // 2])
        raise OSError(errno.ENOSPC, os.strerror(errno.ENOSPC))

    monkeypatch.setattr(os, "write", write)


@pytest.mark.parametrize("action", ["install", "uninstall"])
def test_ac5_failed_in_place_write_restores_the_original(monkeypatch, tmp_path, action):
    # The block is first, so half of the new content differs from the original.
    content = USER * 9 if action == "install" else BLOCK + b"\n" + AFTER * 9
    hosts_file = _patch_hosts(monkeypatch, tmp_path, content)
    monkeypatch.setattr(os, "replace", _raise(errno.EBUSY))
    _write_half_then_fail(monkeypatch, failures=1)
    err = getattr(hosts, action)()
    assert err is not None and "No space left" in err
    assert hosts_file.read_bytes() == content


def test_ac5_failed_restore_says_that_the_file_can_be_damaged(monkeypatch, tmp_path):
    # The new content is longer, so half of the original does not cover half of it.
    original = START_LINE + END_LINE + AFTER * 30
    hosts_file = _patch_hosts(monkeypatch, tmp_path, original)
    monkeypatch.setattr(os, "replace", _raise(errno.EBUSY))
    _write_half_then_fail(monkeypatch, failures=2)
    err = install()
    assert hosts_file.read_bytes() != original
    assert err is not None and "could not be restored" in err
