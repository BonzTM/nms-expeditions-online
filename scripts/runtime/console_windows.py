"""The program under test on Windows, behind pipes or in a real console.

Pipes carry the text exactly, so most checks use them. A pseudo console is the window of a
player: Ctrl+C is a key there, and closing it is the event that Windows sends to a program
when a person closes the window.
https://learn.microsoft.com/en-us/windows/console/creating-a-pseudoconsole-session
"""

import ctypes
import os
import subprocess
import sys
import threading
from ctypes import wintypes
from pathlib import Path

from menu import Menu

_EXTENDED_STARTUPINFO_PRESENT = 0x00080000
_ATTRIBUTE_PSEUDOCONSOLE = 0x00020016
_STILL_ACTIVE = 259
_SIZE = 200 | (50 << 16)  # COORD: 200 columns, 50 rows


# The event also reaches the helper. AttachConsole resets the handlers, so the helper sets its own one afterwards.
_SEND_BREAK = """
import ctypes, sys
from ctypes import wintypes
kernel = ctypes.WinDLL("kernel32", use_last_error=True)
ignore = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.DWORD)(lambda event: True)
kernel.FreeConsole()
if (
    not kernel.AttachConsole(int(sys.argv[1]))
    or not kernel.SetConsoleCtrlHandler(ignore, True)
    or not kernel.GenerateConsoleCtrlEvent(1, 0)
):
    sys.exit(f"error {ctypes.get_last_error()}")
"""


class _StartupInfo(ctypes.Structure):
    _fields_ = [
        ("cb", wintypes.DWORD),
        ("lpReserved", wintypes.LPWSTR),
        ("lpDesktop", wintypes.LPWSTR),
        ("lpTitle", wintypes.LPWSTR),
        ("dwX", wintypes.DWORD),
        ("dwY", wintypes.DWORD),
        ("dwXSize", wintypes.DWORD),
        ("dwYSize", wintypes.DWORD),
        ("dwXCountChars", wintypes.DWORD),
        ("dwYCountChars", wintypes.DWORD),
        ("dwFillAttribute", wintypes.DWORD),
        ("dwFlags", wintypes.DWORD),
        ("wShowWindow", wintypes.WORD),
        ("cbReserved2", wintypes.WORD),
        ("lpReserved2", ctypes.c_void_p),
        ("hStdInput", wintypes.HANDLE),
        ("hStdOutput", wintypes.HANDLE),
        ("hStdError", wintypes.HANDLE),
        ("lpAttributeList", ctypes.c_void_p),
    ]


class _ProcessInformation(ctypes.Structure):
    _fields_ = [
        ("hProcess", wintypes.HANDLE),
        ("hThread", wintypes.HANDLE),
        ("dwProcessId", wintypes.DWORD),
        ("dwThreadId", wintypes.DWORD),
    ]


def _kernel32() -> ctypes.WinDLL:
    """Declare every argument. A handle that ctypes guesses as int loses its upper half."""
    library = ctypes.WinDLL("kernel32", use_last_error=True)
    handle, pointer, size = wintypes.HANDLE, ctypes.c_void_p, ctypes.c_size_t
    library.CreatePipe.argtypes = [pointer, pointer, pointer, wintypes.DWORD]
    library.CreatePseudoConsole.argtypes = [wintypes.DWORD, handle, handle, wintypes.DWORD, pointer]
    library.CreatePseudoConsole.restype = ctypes.c_long
    library.ClosePseudoConsole.argtypes = [handle]
    library.ClosePseudoConsole.restype = None
    library.InitializeProcThreadAttributeList.argtypes = [pointer, wintypes.DWORD, wintypes.DWORD, pointer]
    library.UpdateProcThreadAttribute.argtypes = [pointer, wintypes.DWORD, size, pointer, size, pointer, pointer]
    library.CreateProcessW.argtypes = [
        *(wintypes.LPCWSTR, wintypes.LPWSTR, pointer, pointer, wintypes.BOOL, wintypes.DWORD),
        *(pointer, wintypes.LPCWSTR, pointer, pointer),
    ]
    library.ReadFile.argtypes = [handle, pointer, wintypes.DWORD, pointer, pointer]
    library.WriteFile.argtypes = [handle, pointer, wintypes.DWORD, pointer, pointer]
    library.GetExitCodeProcess.argtypes = [handle, pointer]
    library.CloseHandle.argtypes = [handle]
    library.SetConsoleCtrlHandler.argtypes = [pointer, wintypes.BOOL]
    library.CreateJobObjectW.argtypes = [pointer, wintypes.LPCWSTR]
    library.CreateJobObjectW.restype = handle
    library.AssignProcessToJobObject.argtypes = [handle, handle]
    library.TerminateJobObject.argtypes = [handle, wintypes.UINT]
    return library


def _require(done: int) -> None:
    if not done:
        raise ctypes.WinError(ctypes.get_last_error())


class _Job:
    """Holds the program and every process that it starts. The exe unpacks itself and starts a second one."""

    def __init__(self, process: int) -> None:
        self._kernel = _kernel32()
        self._handle = self._kernel.CreateJobObjectW(None, None)
        _require(self._handle)
        _require(self._kernel.AssignProcessToJobObject(self._handle, process))

    def kill(self) -> None:
        _require(self._kernel.TerminateJobObject(self._handle, 1))


class PipedProgram(Menu):
    def __init__(self, exe: Path) -> None:
        super().__init__()
        self._process = subprocess.Popen(
            [str(exe)],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            cwd=exe.parent,
        )
        self._job = _Job(int(self._process._handle))
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self) -> None:
        while data := os.read(self._process.stdout.fileno(), 65536):
            self._receive(data)

    def _write(self, data: bytes) -> None:
        self._process.stdin.write(data)
        self._process.stdin.flush()

    def exit_code(self) -> int | None:
        return self._process.poll()

    def kill(self) -> None:
        self._job.kill()


class ConsoleProgram(Menu):
    """Reads what the console draws, so only a text that appears for the first time is safe to wait for."""

    def __init__(self, exe: Path) -> None:
        super().__init__()
        self._kernel = _kernel32()
        # A new process inherits the wish to ignore Ctrl+C, and a CI runner can have it.
        _require(self._kernel.SetConsoleCtrlHandler(None, False))
        console_input, self._input = self._pipe()
        self._output, console_output = self._pipe()
        self._console = wintypes.HANDLE()
        result = self._kernel.CreatePseudoConsole(_SIZE, console_input, console_output, 0, ctypes.byref(self._console))
        if result != 0:
            raise ctypes.WinError(result)
        self._process = self._start(exe)
        self._job = _Job(self._process.hProcess)
        self._kernel.CloseHandle(console_input)
        self._kernel.CloseHandle(console_output)
        threading.Thread(target=self._read, daemon=True).start()

    def _pipe(self) -> tuple[wintypes.HANDLE, wintypes.HANDLE]:
        reader, writer = wintypes.HANDLE(), wintypes.HANDLE()
        _require(self._kernel.CreatePipe(ctypes.byref(reader), ctypes.byref(writer), None, 0))
        return reader, writer

    def _start(self, exe: Path) -> _ProcessInformation:
        size = ctypes.c_size_t()
        self._kernel.InitializeProcThreadAttributeList(None, 1, 0, ctypes.byref(size))
        attributes = ctypes.create_string_buffer(size.value)
        _require(self._kernel.InitializeProcThreadAttributeList(attributes, 1, 0, ctypes.byref(size)))
        _require(
            self._kernel.UpdateProcThreadAttribute(
                attributes, 0, _ATTRIBUTE_PSEUDOCONSOLE, self._console, ctypes.sizeof(self._console), None, None
            )
        )
        startup = _StartupInfo(cb=ctypes.sizeof(_StartupInfo))
        startup.dwFlags = 0x100  # STARTF_USESTDHANDLES with no handles: do not inherit the pipes of the driver
        startup.lpAttributeList = ctypes.cast(attributes, ctypes.c_void_p)
        process = _ProcessInformation()
        command = ctypes.create_unicode_buffer(subprocess.list2cmdline([str(exe)]))
        flags = _EXTENDED_STARTUPINFO_PRESENT
        _require(
            self._kernel.CreateProcessW(
                *(None, command, None, None, False, flags, None, str(exe.parent)),
                *(ctypes.byref(startup), ctypes.byref(process)),
            )
        )
        return process

    def _read(self) -> None:
        buffer, count = ctypes.create_string_buffer(65536), wintypes.DWORD()
        while self._kernel.ReadFile(self._output, buffer, len(buffer), ctypes.byref(count), None):
            self._receive(buffer.raw[: count.value])

    def _write(self, data: bytes) -> None:
        """A console sends a carriage return for the Enter key."""
        data = data.replace(b"\n", b"\r")
        count = wintypes.DWORD()
        _require(self._kernel.WriteFile(self._input, data, len(data), ctypes.byref(count), None))

    def exit_code(self) -> int | None:
        code = wintypes.DWORD()
        _require(self._kernel.GetExitCodeProcess(self._process.hProcess, ctypes.byref(code)))
        return None if code.value == _STILL_ACTIVE else code.value

    def press_ctrl_break(self) -> None:
        """No text stands for this key. A helper joins the console and sends the event."""
        pid = str(self._process.dwProcessId)
        done = subprocess.run([sys.executable, "-I", "-c", _SEND_BREAK, pid], capture_output=True, timeout=20)
        if done.returncode:
            raise OSError(f"cannot send Ctrl+Break: {done.returncode:#x} {done.stderr.decode(errors='replace')[-300:]}")

    def close_window(self) -> None:
        """Windows sends CTRL_CLOSE_EVENT to the program. The call can wait for the program, so it gets a thread."""
        threading.Thread(target=self._kernel.ClosePseudoConsole, args=(self._console,), daemon=True).start()

    def kill(self) -> None:
        self._job.kill()
