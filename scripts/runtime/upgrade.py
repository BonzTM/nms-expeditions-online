"""AC-30 on Linux: 1.1.3 and the Go program clean up after each other.

scripts/verify-upgrade.sh runs this inside its container. Each check kills one real program
while its proxy runs, and gives the hosts file to the other one.
"""

import sys
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path

from drive import _require_isolation, _run
from fakes import STATIC
from lab import BLOCK, EXPEDITION, HOSTS_FILE, HOSTS_TEXT, Lab, port_closes, request
from report import CHECKS, check, require

LATER = b"192.0.2.9 later.test\n"
FOLDERS = {"1.1.3": Path("/home/player/old"), "the Go program": Path("/home/player/new")}


@contextmanager
def _computer_of(lab: Lab, name: str) -> Iterator[None]:
    """Use this program. Both have the same expedition file."""
    lab.folder = FOLDERS[name]
    lab.write_expeditions({"SEASON_DATA_CACHE.JSON": EXPEDITION})
    yield
    lab.stop_programs()


def _leave_a_block(lab: Lab, name: str) -> None:
    """Kill the program while its proxy runs. The user then adds a line."""
    with _computer_of(lab, name):
        lab.start_proxy()
    require(port_closes(), "the killed program still has the port")
    require(BLOCK in HOSTS_FILE.read_bytes(), "the killed program left no block, so this proves nothing")
    HOSTS_FILE.write_bytes(HOSTS_FILE.read_bytes() + LATER)
    lab.require_redirects()
    lab.note(f"the hosts file after {name}", HOSTS_FILE.read_bytes())


def _add_pair(old: str, new: str) -> None:
    @check("upgrade", f"AC-30 {new} uninstalls the block of a killed proxy of {old}")
    def _uninstall(lab: Lab) -> None:
        before = lab.hosts_state()[1:]
        _leave_a_block(lab, old)
        with _computer_of(lab, new):
            lab.start().uninstall()
        data, *after = lab.hosts_state()
        require(data == HOSTS_TEXT + LATER, f"the hosts file is different: {data!r}")
        require(tuple(after) == before, f"mode and owner were {before} and are {after}")
        require(lab.resolved(STATIC) != "127.0.0.1", "the redirect is still active")

    @check("upgrade", f"AC-30 {new} runs with the block of {old}")
    def _run_with_it(lab: Lab) -> None:
        _leave_a_block(lab, old)
        with _computer_of(lab, new):
            program = lab.start()
            program.run()
            answer = lab.ask(STATIC, request("GET", "/season", STATIC))
            require(answer["status"] == 200, f"the status is {answer['status']}")
            program.stop()
            program.uninstall()
        data = lab.hosts_state()[0]
        require(data == HOSTS_TEXT + LATER, f"the hosts file is different: {data!r}")


_add_pair("1.1.3", "the Go program")
_add_pair("the Go program", "1.1.3")


def main() -> None:
    _require_isolation()
    evidence = Path("/verify/evidence")
    evidence.mkdir(exist_ok=True)
    lab = Lab(["./run.sh"], FOLDERS["1.1.3"], evidence)
    lines = [_run(lab, item) for item in CHECKS if item.group == "upgrade"]
    (evidence / "results.tsv").write_text("".join(f"{line}\n" for line in lines))
    sys.exit(any(not line.startswith("PASS") for line in lines))


if __name__ == "__main__":
    main()
