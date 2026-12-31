"""Hosts file management — install/uninstall NMS server redirects.

The file is handled as bytes, because its encoding and line endings belong to the user.
Pure functions compute the new content. The functions below them do the I/O.
"""

import errno
import io
import os
import stat
import subprocess
import tempfile

from nms_expeditions_online.platform_utils import _system32_path, get_hosts_path, is_windows

SENTINEL_START = "# NMS-EXPEDITIONS-ONLINE-START"
SENTINEL_END = "# NMS-EXPEDITIONS-ONLINE-END"

HOSTS_ENTRIES = [
    "127.0.0.1 merged-nms-auth.nomanssky.com",
    "127.0.0.1 merged-nms-static.nomanssky.com",
    "127.0.0.1 merged-nms-discovery.nomanssky.com",
    "127.0.0.1 merged-nms-contentreport.nomanssky.com",
]

_REDIRECTS = {tuple(entry.encode("ascii").split()) for entry in HOSTS_ENTRIES}

# The mode that 1.1.1 and 1.1.2 leave, and the usual mode of a hosts file.
_BROKEN_MODE = 0o600
_USUAL_MODE = 0o644

# A filesystem or a policy can refuse a single attribute. shutil.copystat() ignores the same errors.
_IGNORED_XATTR_ERRORS = {errno.EPERM, errno.EACCES, errno.EINVAL, errno.ENODATA, errno.ENOTSUP}

# Errors of a rename, or of a temp file beside the target, when the hosts file is a mount of its own.
_MOUNTED_FILE_ERRORS = {errno.EBUSY, errno.EXDEV, errno.EROFS}


class _MarkerError(ValueError):
    """The markers do not enclose exactly one block, so nobody can tell which lines are ours."""


class _RestoreError(Exception):
    """A write failed and the original content could not be put back."""


# --- Pure functions: bytes in, bytes out ---


def _split_lines(content: bytes) -> list[bytes]:
    """Split after each LF and keep the line endings. A lone CR does not end a line for the resolver."""
    return io.BytesIO(content).readlines()


def _text_after_end_marker(line: bytes) -> bytes:
    """Return the user's text on the END line, or nothing.

    Without a final newline, a line that somebody appends to the file lands there.
    """
    marker = SENTINEL_END.encode("ascii")
    text = line.removeprefix(marker)
    return text if line.startswith(marker) and text.strip() and marker not in text else b""


def _find_marker(lines: list[bytes], sentinel: str, name: str) -> int | None:
    """Return the index of the only line with this marker, or None. Raise if it is edited or repeated."""
    marker = sentinel.encode("ascii")
    found = [i for i, line in enumerate(lines) if marker.lstrip(b"# ") in line]
    for i in found:
        joined = sentinel == SENTINEL_END and _text_after_end_marker(lines[i])
        if lines[i].strip() != marker and not joined:
            raise _MarkerError(f"the {name} marker was edited (line {i + 1})")
    if len(found) > 1:
        numbers = ", ".join(str(i + 1) for i in found)
        raise _MarkerError(f"the {name} marker is repeated (lines {numbers})")
    return found[0] if found else None


def _find_block(lines: list[bytes]) -> tuple[int, int] | None:
    """Return the indexes of the START and END lines, or None without a block."""
    start = _find_marker(lines, SENTINEL_START, "START")
    end = _find_marker(lines, SENTINEL_END, "END")
    if start is None and end is None:
        return None
    if start is None:
        raise _MarkerError(f"the START marker is missing (END is on line {end + 1})")
    if end is None:
        raise _MarkerError(f"the END marker is missing (START is on line {start + 1})")
    if end < start:
        raise _MarkerError(f"the END marker is before the START marker (lines {end + 1} and {start + 1})")
    return start, end


def _active_redirects(lines: list[bytes]) -> set[tuple[bytes, ...]]:
    """Return the (address, host) pairs of ours that the resolver sees in these lines."""
    active = set()
    for line in lines:
        fields = line.split(b"#", 1)[0].lower().split()
        active.update((fields[0], host) for host in fields[1:])
    return active & _REDIRECTS


def _has_complete_block(content: bytes) -> bool:
    lines = _split_lines(content)
    block = _find_block(lines)
    return block is not None and _active_redirects(lines[block[0] : block[1]]) == _REDIRECTS


def _newline_of(lines: list[bytes], default: bytes) -> bytes:
    """Return the line ending of the last line that has one."""
    terminated = [line for line in lines if line.endswith(b"\n")]
    if not terminated:
        return default
    return b"\r\n" if terminated[-1].endswith(b"\r\n") else b"\n"


def _add_block(content: bytes, default_newline: bytes) -> bytes:
    """Append the block, or renew an incomplete one in its place.

    If the content has no final newline, the block gets none either. _remove_block
    uses this to give back the exact original. Text after the END marker gets its own line.
    """
    lines = _split_lines(content)
    block = _find_block(lines)
    user_text = _text_after_end_marker(lines[block[1]]) if block else b""
    if _has_complete_block(content) and not user_text:
        return content
    newline = _newline_of(lines[: block[0] + 1] if block else lines, default_newline)
    text = newline.join(line.encode("ascii") for line in [SENTINEL_START, *HOSTS_ENTRIES, SENTINEL_END])

    if block:
        start, end = block
        ending = newline + user_text if user_text else lines[end][len(lines[end].rstrip(b"\r\n")) :]
        return b"".join(lines[:start]) + text + ending + b"".join(lines[end + 1 :])
    if content and not content.endswith(b"\n"):
        return content + newline + text
    return content + text + newline


def _remove_block(content: bytes) -> bytes:
    """Remove the block and nothing else. Text after the END marker stays as its own line."""
    lines = _split_lines(content)
    block = _find_block(lines)
    if block is None:
        return content
    start, end = block
    before, after = b"".join(lines[:start]), b"".join(lines[end + 1 :])
    user_text = _text_after_end_marker(lines[end])
    if not user_text and not lines[end].endswith(b"\n"):
        # The original had no final newline: _add_block put one before the block.
        before = before.removesuffix(b"\r\n" if lines[start].endswith(b"\r\n") else b"\n")
    return before + user_text + after


# --- I/O ---


def _read_hosts(path: str) -> bytes:
    with open(path, "rb") as f:
        return f.read()


def _copy_xattrs(path: str, fd: int) -> None:
    """Copy the extended attributes, such as the SELinux label and the ACL, where the platform has them."""
    if not hasattr(os, "listxattr"):
        return
    try:
        names = os.listxattr(path)
    except OSError as e:
        if e.errno not in _IGNORED_XATTR_ERRORS:
            raise
        return
    for name in names:
        try:
            os.setxattr(fd, name, os.getxattr(path, name))
        except OSError as e:
            if e.errno not in _IGNORED_XATTR_ERRORS:
                raise


def _replace_file(path: str, content: bytes) -> None:
    """Replace a file atomically and keep its owner, mode and extended attributes (POSIX).

    The temp file is in the same directory, so os.replace() stays on one filesystem.
    The metadata goes through the descriptor, so a swapped temp name cannot redirect it.
    """
    info = os.stat(path)
    fd, tmp_path = tempfile.mkstemp(dir=os.path.dirname(path), prefix=".hosts_tmp_")
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(content)
            f.flush()
            os.fchown(f.fileno(), info.st_uid, info.st_gid)
            _copy_xattrs(path, f.fileno())
            os.fchmod(f.fileno(), stat.S_IMODE(info.st_mode))
            os.fsync(f.fileno())
        os.replace(tmp_path, path)
    except BaseException:
        # Clean up the temp file if the write or the rename failed
        try:
            os.unlink(tmp_path)
        except OSError:
            pass
        raise


def _overwrite(fd: int, content: bytes) -> None:
    os.lseek(fd, 0, os.SEEK_SET)
    rest = memoryview(content)
    while rest:
        rest = rest[os.write(fd, rest) :]
    os.ftruncate(fd, len(content))
    os.fsync(fd)


def _restore(fd: int, path: str, original: bytes) -> bool:
    """Put the original content back. Return whether the file has it."""
    try:
        _overwrite(fd, original)
        return True
    except OSError:
        pass
    try:
        return _read_hosts(path) == original  # the failed write possibly changed nothing
    except OSError:
        return False


def _write_in_place(path: str, content: bytes, original: bytes) -> None:
    """Write into the existing file. If that fails, put the original content back."""
    fd = os.open(path, os.O_RDWR | getattr(os, "O_BINARY", 0))
    try:
        _overwrite(fd, content)
    except BaseException as e:
        if not _restore(fd, path, original):
            raise _RestoreError(
                f"Writing {path} failed and the original content could not be restored. "
                "The file can be damaged. Check it by hand."
            ) from e
        raise
    finally:
        os.close(fd)


def _write_hosts(path: str, content: bytes, original: bytes) -> None:
    """Write the hosts file through a symlink, with the method that keeps its metadata."""
    target = os.path.realpath(path)
    if is_windows():
        # A replaced file would take the ACL of the temp file. The same file keeps its own.
        _write_in_place(target, content, original)
        return
    try:
        _replace_file(target, content)
    except OSError as e:
        if e.errno not in _MOUNTED_FILE_ERRORS:
            raise
        # A container mounts the hosts file itself. It can be written, but not replaced.
        _write_in_place(target, content, original)


def _describe_error(error: Exception, path: str) -> str:
    """Return the message that the user sees for a failed read or write."""
    if isinstance(error, _MarkerError):
        return (
            f"The NMS block in {path} is damaged: {error}. Nothing was changed. "
            "Open the file in a text editor. Delete the NMS-EXPEDITIONS-ONLINE markers "
            "and the nomanssky.com redirects. Keep any text of your own on these lines. Then try again."
        )
    if not isinstance(error, OSError):
        return str(error)
    if isinstance(error, FileNotFoundError):
        return f"The hosts file {path} does not exist. Create it, then try again."
    if isinstance(error, PermissionError):
        return (
            f"Permission denied for hosts file {path}. Run as administrator. "
            "If you did, the file is write-protected or another program, such as an antivirus, blocks it."
        )
    if error.errno == errno.EROFS:
        return f"The hosts file {path} is on a read-only filesystem and cannot be changed."
    if error.errno == errno.EBUSY:
        return f"The hosts file {path} is busy. Close programs that use it, then try again."
    return f"Could not change the hosts file {path}: {error.strerror or error}"


def _flush_dns_cache() -> None:
    """Flush the system DNS cache so hosts file changes take effect immediately."""
    if is_windows():
        try:
            subprocess.run(
                [_system32_path("ipconfig.exe"), "/flushdns"],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
        except Exception:
            pass


def _leftover_error(path: str) -> str | None:
    """Read the hosts file again and name each redirect that is still active."""
    remaining = _active_redirects(_split_lines(_read_hosts(path)))
    if not remaining:
        return None
    names = ", ".join(sorted(host.decode("ascii") for _, host in remaining))
    return f"These redirects are still active in {path}: {names}. Delete these lines by hand in a text editor."


# --- Public functions ---


def is_installed() -> bool:
    """Check that all redirects are active inside a valid block."""
    try:
        return _has_complete_block(_read_hosts(get_hosts_path()))
    except (OSError, _MarkerError):
        return False


def has_leftover_redirects() -> bool:
    """Check if any redirect is active anywhere, also outside a valid block. False if the file is unreadable."""
    try:
        return bool(_active_redirects(_split_lines(_read_hosts(get_hosts_path()))))
    except OSError:
        return False


def ensure_readable() -> str | None:
    """Let all users read the hosts file again (POSIX). Returns error message or None.

    Versions 1.1.1 and 1.1.2 left it at 0600, which breaks name lookups for other users.
    Any other mode is the choice of the user and stays.
    """
    if is_windows():
        return None
    path = get_hosts_path()
    try:
        if stat.S_IMODE(os.stat(path).st_mode) == _BROKEN_MODE:
            os.chmod(path, _USUAL_MODE)
    except OSError as e:
        return _describe_error(e, path)
    return None


def install() -> str | None:
    """Add NMS redirect entries to the hosts file. Returns error message or None."""
    path = get_hosts_path()
    try:
        original = _read_hosts(path)
        content = _add_block(original, os.linesep.encode("ascii"))
        if content != original:
            _write_hosts(path, content, original)
            _flush_dns_cache()
    except (OSError, _MarkerError, _RestoreError) as e:
        return _describe_error(e, path)
    return ensure_readable()


def uninstall() -> str | None:
    """Remove NMS redirect entries from the hosts file. Returns error message or None."""
    path = get_hosts_path()
    try:
        original = _read_hosts(path)
        content = _remove_block(original)
        if content != original:
            _write_hosts(path, content, original)
            _flush_dns_cache()
        return ensure_readable() or _leftover_error(path)
    except (OSError, _MarkerError, _RestoreError) as e:
        return _describe_error(e, path)
