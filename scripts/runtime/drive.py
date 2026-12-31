"""Runs one group of checks inside the container of scripts/verify-runtime.sh."""

import argparse
import json
import re
import sys
from pathlib import Path

import checks_hosts  # noqa: F401  (the import registers the checks)
import checks_life  # noqa: F401
import checks_wire  # noqa: F401
from lab import HOSTS_FILE, Lab
from menu import wait_until
from report import CHECKS, Check, run_check


def _require_isolation() -> None:
    """Stop when this place could reach a real server or proves nothing about the hosts file."""
    interfaces = {file.name for file in Path("/sys/class/net").iterdir()}
    if interfaces != {"lo"}:
        raise RuntimeError(f"the container has a network: {interfaces}")
    if f" {HOSTS_FILE} " in Path("/proc/self/mountinfo").read_text():
        raise RuntimeError(f"{HOSTS_FILE} is a mount")


def _run(lab: Lab, item: Check) -> str:
    lab.reset()

    def details() -> str:
        consoles = "\n".join(program.output for program in lab.programs)
        return "\n".join([*lab.notes, "--- the whole console", consoles])

    line = run_check(item, lab, lab.evidence, details)
    if not lab.shared:
        lab.stop_programs()
    return line


def _stay_up(lab: Lab) -> None:
    lab.reset()
    program = lab.start_proxy()
    print("The proxy runs.", flush=True)
    wait_until(program.has_ended, 8 * 3600)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--group")
    parser.add_argument("--only", default="")
    parser.add_argument("--groups", action="store_true", help="print the groups and the number of checks")
    parser.add_argument("--keep", action="store_true")
    parser.add_argument("command", nargs="*")
    options = parser.parse_args()
    chosen = [item for item in CHECKS if re.search(options.only, item.name)]
    if options.groups:
        for group in dict.fromkeys(item.group for item in chosen):
            print(group, sum(item.group == group for item in chosen))
        return
    _require_isolation()
    evidence = Path("/verify/evidence")
    evidence.mkdir(exist_ok=True)
    lab = Lab(options.command, Path.cwd(), evidence)
    if options.keep:
        _stay_up(lab)
        return
    lines = [_run(lab, item) for item in chosen if item.group == options.group]
    lab.stop_programs()
    (evidence / "results.tsv").write_text("".join(f"{line}\n" for line in lines))


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, json.JSONDecodeError) as error:
        print(f"verify-runtime: {type(error).__name__}: {error}", file=sys.stderr)
        sys.exit(2)
