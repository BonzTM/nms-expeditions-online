"""Differences between Windows and Linux."""

import os
import platform
import subprocess
import sys
from collections.abc import Sequence

PACKAGE = "nms_expeditions_online"


def is_windows() -> bool:
    return platform.system() == "Windows"


def _system_directory() -> str:
    """Return the Windows system directory. The API ignores the SYSTEMROOT variable, which a user can change."""
    if sys.platform == "win32":
        import ctypes

        buffer = ctypes.create_unicode_buffer(260)
        length = ctypes.windll.kernel32.GetSystemDirectoryW(buffer, len(buffer))
        if not 0 < length < len(buffer):
            raise OSError("Windows did not return the system directory")
        return buffer.value
    return r"C:\Windows\System32"


def _system32_path(exe_name: str) -> str:
    """Return the full path to an executable in System32, avoiding search-order hijacking."""
    return os.path.join(_system_directory(), exe_name)


def is_admin() -> bool:
    if sys.platform == "win32":
        import ctypes

        return bool(ctypes.windll.shell32.IsUserAnAdmin())
    return os.getuid() == 0


def relaunch_parameters(argv: Sequence[str], frozen: bool) -> str:
    """Return the parameters that start this program again with the same user arguments.

    The new process starts in another directory, so the path of the expedition file becomes absolute.
    """
    user_arguments = [value if value.startswith("-") else os.path.abspath(value) for value in argv[1:]]
    module = [] if frozen else ["-m", PACKAGE]
    return subprocess.list2cmdline(module + user_arguments)


def _elevate() -> bool:
    """Start this program again with administrator rights. Return False when Windows refuses."""
    if sys.platform == "win32":
        import ctypes

        parameters = relaunch_parameters(sys.argv, getattr(sys, "frozen", False))
        result = ctypes.windll.shell32.ShellExecuteW(None, "runas", sys.executable, parameters, get_app_dir(), 1)
        return bool(result > 32)
    return False


def require_admin() -> None:
    """Return only with root or administrator rights. Otherwise relaunch or exit with code 1."""
    if is_admin():
        return
    if not is_windows():
        print("ERROR: This program must be run as root (sudo).")
        sys.exit(1)
    if not _elevate():
        print("ERROR: Failed to elevate to administrator.")
        sys.exit(1)
    sys.exit(0)


def enable_escape_sequences() -> bool:
    """Make the console understand ANSI escape sequences. Windows needs a mode for it, other terminals do not."""
    if sys.platform == "win32":
        import ctypes
        from ctypes import wintypes

        std_output_handle, virtual_terminal_processing = -11, 0x0004
        kernel32 = ctypes.WinDLL("kernel32")
        kernel32.GetStdHandle.restype = wintypes.HANDLE
        output = wintypes.HANDLE(kernel32.GetStdHandle(std_output_handle))
        mode = wintypes.DWORD()
        if not kernel32.GetConsoleMode(output, ctypes.byref(mode)):
            return False
        return bool(kernel32.SetConsoleMode(output, mode.value | virtual_terminal_processing))
    return True


def get_app_dir() -> str:
    """Get the directory where the exe (or script) lives."""
    if getattr(sys, "frozen", False):
        return os.path.dirname(sys.executable)
    return os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def get_hosts_path() -> str:
    if is_windows():
        return os.path.join(_system_directory(), "drivers", "etc", "hosts")
    return "/etc/hosts"
