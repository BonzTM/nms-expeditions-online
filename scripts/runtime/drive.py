"""Runs one group of checks inside the container of scripts/verify-runtime.sh."""

import argparse
import json
import re
import sys
import traceback
from pathlib import Path

import checks_hosts  # noqa: F401  (the import registers the checks)
import checks_life  # noqa: F401
import checks_wire  # noqa: F401
from lab import CHECKS, HOSTS_FILE, Check, Failed, Lab, Skipped
from program import Unexpected, wait_until


def _require_isolation() -> None:
    """Stop when this place could reach a real server or proves nothing about the hosts file."""
    interfaces = {file.name for file in Path("/sys/class/net").iterdir()}
    if interfaces != {"lo"}:
        raise RuntimeError(f"the container has a network: {interfaces}")
    if f" {HOSTS_FILE} " in Path("/proc/self/mountinfo").read_text():
        raise RuntimeError(f"{HOSTS_FILE} is a mount")


def _result(lab: Lab, item: Check) -> tuple[str, str]:
    try:
        item.run(lab)
    except Skipped as reason:
        return "SKIP", str(reason)
    except (Failed, Unexpected) as reason:
        return "FAIL", str(reason)
    except Exception:
        return "FAIL", traceback.format_exc()
    return "PASS", ""


def _run(lab: Lab, item: Check) -> str:
    file = re.sub(r"[^a-z0-9]+", "-", item.name.lower()).strip("-") + ".txt"
    lab.reset()
    status, reason = _result(lab, item)
    consoles = "\n".join(program.output for program in lab.programs)
    notes = "\n".join(lab.notes)
    (lab.evidence / file).write_text(f"{status} {item.name}\n{reason}\n\n{notes}\n--- the whole console\n{consoles}")
    if not lab.shared:
        lab.stop_programs()
    short = " ".join(reason.split("\n")[-2 if "Traceback" in reason else 0].split())[:220]
    line = "\t".join([status, item.name, file, short]).rstrip()
    print(line, flush=True)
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
