"""AC-1 to AC-7: the hosts file and the expedition file."""

import json
from pathlib import Path

from fakes import STATIC
from lab import (
    BLOCK,
    ENTRIES,
    EXPEDITION,
    EXPEDITION_NAME,
    HOSTS_FILE,
    HOSTS_TEXT,
    Lab,
    request,
)
from menu import end_of, visible
from program import PLAYER, Program, as_player
from report import check, require

HOSTS_VARIANTS = {
    "a plain file": HOSTS_TEXT,
    "a file with CRLF": HOSTS_TEXT.replace(b"\n", b"\r\n"),
    "bytes that are not UTF-8": HOSTS_TEXT + b"192.0.2.8 k\xfcche.test # M\xfcller\n",
    "no final newline": HOSTS_TEXT.rstrip(b"\n"),
    "empty lines at the end": HOSTS_TEXT + b"\n\n\n",
}


def _install_and_require(lab: Lab, program: Program) -> bytes:
    lab.install(program)
    data, _, _ = lab.hosts_state()
    active = [" ".join(line.split()) for line in data.decode("latin-1").splitlines()]
    require(all(entry in active for entry in ENTRIES), "install did not write the four entries")
    lab.require_redirects()
    return data


def _round_trip(lab: Lab, original: bytes) -> None:
    program = lab.start()
    installed = _install_and_require(lab, program)
    require(original.rstrip(b"\r\n") in installed, "install changed the lines of the user")
    program.uninstall()
    data, _, _ = lab.hosts_state()
    require(data == original, f"{original[-60:]!r} became {data[-60:]!r}")
    require(lab.resolved(STATIC) != "127.0.0.1", "the redirect is still active")


def _add_round_trip(title: str, original: bytes) -> None:
    @check("hosts", f"AC-1 install and uninstall keep {title}")
    def _run(lab: Lab) -> None:
        lab.write_hosts(original)
        _round_trip(lab, original)


for _title, _original in HOSTS_VARIANTS.items():
    _add_round_trip(_title, _original)


@check("hosts", "AC-1 install and uninstall keep the mode and the owner")
def _mode_and_owner(lab: Lab) -> None:
    lab.write_hosts(HOSTS_TEXT, 0o664, (PLAYER.pw_uid, 4))
    before = lab.hosts_state()[1:]
    program = lab.start()
    for action in (program.install, program.uninstall):
        action()
        after = lab.hosts_state()[1:]
        require(after == before, f"{action.__name__} changed {before} to {after}")


@check("hosts", "AC-1 uninstall keeps lines that came after the block")
def _lines_after(lab: Lab) -> None:
    program = lab.start()
    installed = _install_and_require(lab, program)
    later = b"192.0.2.9 later.test\n\n"
    HOSTS_FILE.write_bytes(installed + later)
    program.uninstall()
    data, _, _ = lab.hosts_state()
    require(data == HOSTS_TEXT + later, f"the file is different: {data!r}")


@check("hosts", "AC-1 a symlink stays a symlink")
def _symlink(lab: Lab) -> None:
    target = Path("/etc/hosts.real")
    target.write_bytes(HOSTS_TEXT)
    target.chmod(0o644)
    HOSTS_FILE.unlink()
    HOSTS_FILE.symlink_to(target)
    program = lab.start()
    _install_and_require(lab, program)
    require(HOSTS_FILE.is_symlink(), "install replaced the symlink")
    program.uninstall()
    require(HOSTS_FILE.is_symlink(), "uninstall replaced the symlink")
    require(target.read_bytes() == HOSTS_TEXT, "the target is different")


def _require_readable(lab: Lab) -> None:
    lab.hosts_state()
    done = as_player(["cat", "/etc/hosts"])
    require(done.returncode == 0 and "localhost" in done.stdout, f"the player cannot read it: {done.stderr.strip()}")


@check("hosts", "AC-2 install repairs a hosts file with mode 0600")
def _repair_install(lab: Lab) -> None:
    lab.write_hosts(HOSTS_TEXT, 0o600)
    lab.start().install()
    _require_readable(lab)


@check("hosts", "AC-2 uninstall repairs a hosts file with mode 0600")
def _repair_uninstall(lab: Lab) -> None:
    lab.write_hosts(HOSTS_TEXT + BLOCK, 0o600)
    lab.start().uninstall()
    _require_readable(lab)
    require(HOSTS_FILE.read_bytes() == HOSTS_TEXT, "the content is different")


@check("hosts", "AC-2 run repairs a hosts file with mode 0600")
def _repair_run(lab: Lab) -> None:
    lab.write_hosts(HOSTS_TEXT + BLOCK, 0o600)
    lab.start().run()
    _require_readable(lab)
    lab.require_redirects()


_START, *_MIDDLE, _END = BLOCK.splitlines(keepends=True)
_LINES = b"".join(_MIDDLE)
BROKEN_BLOCKS = {
    "without an end marker": _START + _LINES,
    "without a start marker": _LINES + _END,
    "with two start markers": _START + _START + _LINES + _END,
    "with two blocks": BLOCK + BLOCK,
    "with the markers in the wrong order": _END + _LINES + _START,
}


def _add_refusals(title: str, block: bytes) -> None:
    broken = HOSTS_TEXT + block + b"192.0.2.9 later.test\n"

    def refuses(lab: Lab, action: str) -> None:
        lab.write_hosts(broken)
        program = lab.start()
        text = visible(getattr(program, action)())
        data, _, _ = lab.hosts_state()
        require(data == broken, f"{action} changed the file to {data!r}")
        words = text.lower()
        require("success" not in words and "restored" not in words, f"{action} reports success: {end_of(text)!r}")
        require("marker" in words or "nms-expeditions-online-" in words, f"no reason in {end_of(text)!r}")

    check("markers", f"AC-3 install refuses a block {title}")(lambda lab: refuses(lab, "install"))
    check("markers", f"AC-3 uninstall refuses a block {title}")(lambda lab: refuses(lab, "uninstall"))


for _title, _block in BROKEN_BLOCKS.items():
    _add_refusals(_title, _block)


@check("markers", "AC-5 a missing hosts file gives no traceback")
def _missing_hosts(lab: Lab) -> None:
    HOSTS_FILE.unlink()
    program = lab.start()
    program.install()
    require("Traceback" not in program.output, "the program shows a traceback")
    require(program.leave() == 0, "the program does not end with 0")


# The expedition file


def _season_from(lab: Lab, program: Program) -> int:
    lab.install(program)
    program.run()
    answer = lab.ask(STATIC, request("GET", "/season", STATIC))
    return json.loads(answer["body"].encode("latin-1"))["SeasonId"]


def _add_file_name(name: str) -> None:
    @check("files", f"AC-6 the program finds {name}")
    def _run(lab: Lab) -> None:
        lab.write_expeditions({name: EXPEDITION | {"SeasonId": 22}})
        season = _season_from(lab, lab.start())
        require(season == 22, f"/season has the season {season}")


for _name in ("SEASON_DATA_CACHE_S22.JSON", "SEASON_DATA_CACHE (1).JSON", "x.json"):
    _add_file_name(_name)


@check("files", "AC-6 the first argument can name the file")
def _path_argument(lab: Lab) -> None:
    other = Path(PLAYER.pw_dir, "my season.json")
    other.write_text(json.dumps(EXPEDITION | {"SeasonId": 33}))
    other.chmod(0o644)
    season = _season_from(lab, lab.start(str(other)))
    require(season == 33, f"/season has the season {season}")


@check("files", "AC-6 several files cause one question in a session")
def _one_question(lab: Lab) -> None:
    files = {"a.json": EXPEDITION | {"SeasonId": 1}, "b.json": EXPEDITION | {"SeasonId": 2}}
    lab.write_expeditions(files | {"notes.json": b'{"no": "season"}'})
    program = lab.start(answer_file="b.json")
    season = _season_from(lab, program)
    program.stop()
    lab.note("questions", program.file_questions)
    require(season == 2, f"/season has the season {season}")
    require(program.file_questions == 1, f"the program asked {program.file_questions} times")


@check("files", "AC-7 a file with a byte order mark works")
def _byte_order_mark(lab: Lab) -> None:
    lab.write_expeditions({EXPEDITION_NAME: b"\xef\xbb\xbf" + json.dumps(EXPEDITION).encode()})
    require(_season_from(lab, lab.start()) == EXPEDITION["SeasonId"], "wrong season")


def _add_bad_file(title: str, content: bytes) -> None:
    @check("files", f"AC-7 the program refuses {title}")
    def _run(lab: Lab) -> None:
        lab.write_hosts(HOSTS_TEXT + BLOCK)
        lab.write_expeditions({EXPEDITION_NAME: content})
        program = lab.start()
        running, _ = program.choose_run()
        require(not running, "the proxy runs without a usable expedition")
        require("Traceback" not in program.output, "the program shows a traceback")
        reason = visible(program.output).lower()
        require("json" in reason or "seasonid" in reason, "no reason on the console")


_add_bad_file("a file that is not JSON", b"<html>not found</html>")
_add_bad_file("a file without a season number", b'{"SeasonId": "seven"}')
