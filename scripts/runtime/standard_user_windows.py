"""Starts a program without administrator rights.

The token is the one that Windows makes for an administrator before the question of UAC: the
group Administrators can only deny, the strong privileges are gone and the integrity is medium.
RunAsInvoker is the switch that makes Windows ignore a manifest that asks for these rights.
https://learn.microsoft.com/windows/win32/api/securitybaseapi/nf-securitybaseapi-createrestrictedtoken
"""

import ctypes
import msvcrt
import os
import subprocess
import tempfile
from ctypes import wintypes
from pathlib import Path
from typing import NamedTuple

from console_windows import _ProcessInformation, _require, _StartupInfo

_TOKEN_ALL_ACCESS = 0xF01FF
_LUA_TOKEN = 4
_TOKEN_ELEVATION = 20
_TOKEN_INTEGRITY_LEVEL = 25
_SE_GROUP_INTEGRITY = 0x20
_MEDIUM_INTEGRITY = "S-1-16-8192"
_STARTF_USESTDHANDLES = 0x100
_WAIT_TIMEOUT = 258


class Result(NamedTuple):
    code: int
    output: str
    elevated: bool  # what Windows says about the token of the program


class _Label(ctypes.Structure):
    """TOKEN_MANDATORY_LABEL."""

    _fields_ = [("sid", ctypes.c_void_p), ("attributes", wintypes.DWORD)]


def _libraries() -> tuple[ctypes.WinDLL, ctypes.WinDLL]:
    """Declare every argument. A handle that ctypes guesses as int loses its upper half."""
    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    security = ctypes.WinDLL("advapi32", use_last_error=True)
    handle, pointer, number = wintypes.HANDLE, ctypes.c_void_p, wintypes.DWORD
    kernel.GetCurrentProcess.restype = handle
    kernel.WaitForSingleObject.argtypes = [handle, number]
    kernel.TerminateProcess.argtypes = [handle, wintypes.UINT]
    kernel.GetExitCodeProcess.argtypes = [handle, pointer]
    kernel.CloseHandle.argtypes = [handle]
    security.OpenProcessToken.argtypes = [handle, number, pointer]
    security.CreateRestrictedToken.argtypes = [
        handle,
        number,
        number,
        pointer,
        number,
        pointer,
        number,
        pointer,
        pointer,
    ]
    security.ConvertStringSidToSidW.argtypes = [wintypes.LPCWSTR, pointer]
    security.GetLengthSid.argtypes = [pointer]
    security.GetLengthSid.restype = number
    security.SetTokenInformation.argtypes = [handle, ctypes.c_int, pointer, number]
    security.GetTokenInformation.argtypes = [handle, ctypes.c_int, pointer, number, pointer]
    security.CreateProcessAsUserW.argtypes = [
        *(handle, wintypes.LPCWSTR, wintypes.LPWSTR, pointer, pointer, wintypes.BOOL, number),
        *(pointer, wintypes.LPCWSTR, pointer, pointer),
    ]
    return kernel, security


def _standard_token(kernel: ctypes.WinDLL, security: ctypes.WinDLL) -> wintypes.HANDLE:
    own, token, sid = wintypes.HANDLE(), wintypes.HANDLE(), ctypes.c_void_p()
    _require(security.OpenProcessToken(kernel.GetCurrentProcess(), _TOKEN_ALL_ACCESS, ctypes.byref(own)))
    _require(security.CreateRestrictedToken(own, _LUA_TOKEN, 0, None, 0, None, 0, None, ctypes.byref(token)))
    kernel.CloseHandle(own)
    _require(security.ConvertStringSidToSidW(_MEDIUM_INTEGRITY, ctypes.byref(sid)))
    label = _Label(sid, _SE_GROUP_INTEGRITY)
    size = ctypes.sizeof(label) + security.GetLengthSid(sid)
    _require(security.SetTokenInformation(token, _TOKEN_INTEGRITY_LEVEL, ctypes.byref(label), size))
    return token


def _is_elevated(security: ctypes.WinDLL, token: wintypes.HANDLE) -> bool:
    value, size = wintypes.DWORD(), wintypes.DWORD()
    _require(
        security.GetTokenInformation(
            token, _TOKEN_ELEVATION, ctypes.byref(value), ctypes.sizeof(value), ctypes.byref(size)
        )
    )
    return bool(value.value)


def run_without_rights(exe: Path, text: str, *, ignore_manifest: bool = True, seconds: int = 30) -> Result:
    """Run the program with this text as its input. Raise OSError when Windows does not start it."""
    kernel, security = _libraries()
    # The folder belongs to Administrators, and this group cannot allow anything now.
    subprocess.run(
        ["icacls.exe", str(exe.parent), "/grant", "*S-1-5-32-545:(OI)(CI)RX"],
        check=True,
        capture_output=True,
        timeout=60,
    )
    token = _standard_token(kernel, security)
    with tempfile.TemporaryFile() as source, tempfile.TemporaryFile() as target:
        source.write(text.encode())
        source.seek(0)
        if ignore_manifest:
            os.environ["__COMPAT_LAYER"] = "RunAsInvoker"
        try:
            code = _run(kernel, security, token, exe, (source.fileno(), target.fileno()), seconds)
        finally:
            os.environ.pop("__COMPAT_LAYER", None)
        target.seek(0)
        output = target.read().decode("utf-8", "replace")
    result = Result(code, output, _is_elevated(security, token))
    kernel.CloseHandle(token)
    return result


def _run(
    kernel: ctypes.WinDLL,
    security: ctypes.WinDLL,
    token: wintypes.HANDLE,
    exe: Path,
    files: tuple[int, int],
    seconds: int,
) -> int:
    handles = [msvcrt.get_osfhandle(file) for file in files]
    for handle in handles:
        os.set_handle_inheritable(handle, True)
    startup = _StartupInfo(cb=ctypes.sizeof(_StartupInfo), dwFlags=_STARTF_USESTDHANDLES)
    startup.hStdInput, startup.hStdOutput, startup.hStdError = handles[0], handles[1], handles[1]
    process = _ProcessInformation()
    command = ctypes.create_unicode_buffer(subprocess.list2cmdline([str(exe)]))
    _require(
        security.CreateProcessAsUserW(
            *(token, None, command, None, None, True, 0, None, str(exe.parent)),
            *(ctypes.byref(startup), ctypes.byref(process)),
        )
    )
    if kernel.WaitForSingleObject(process.hProcess, seconds * 1000) == _WAIT_TIMEOUT:
        kernel.TerminateProcess(process.hProcess, 259)
    code = wintypes.DWORD()
    _require(kernel.GetExitCodeProcess(process.hProcess, ctypes.byref(code)))
    kernel.CloseHandle(process.hThread)
    kernel.CloseHandle(process.hProcess)
    return code.value
