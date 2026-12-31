"""The list of checks and their results, for both runtime drivers."""

import re
import traceback
from collections.abc import Callable
from pathlib import Path
from typing import Any

from menu import Unexpected

Run = Callable[[Any], None]


class Failed(Exception):
    """The program broke the rule that a check protects."""


class Skipped(Exception):
    """The check cannot say anything about this program."""


class Check:
    def __init__(self, group: str, name: str, run: Run) -> None:
        self.group, self.name, self.run = group, name, run


CHECKS: list[Check] = []


def check(group: str, name: str) -> Callable[[Run], Run]:
    def add(run: Run) -> Run:
        CHECKS.append(Check(group, name, run))
        return run

    return add


def require(condition: object, reason: str) -> None:
    if not condition:
        raise Failed(reason)


def _result(item: Check, lab: object) -> tuple[str, str]:
    try:
        item.run(lab)
    except Skipped as reason:
        return "SKIP", str(reason)
    except (Failed, Unexpected) as reason:
        return "FAIL", str(reason)
    except Exception:
        return "FAIL", traceback.format_exc()
    return "PASS", ""


def run_check(item: Check, lab: object, evidence: Path, details: Callable[[], str]) -> str:
    """Run one check, keep its evidence and print its line: result, name, file, reason."""
    file = re.sub(r"[^a-z0-9]+", "-", item.name.lower()).strip("-") + ".txt"
    status, reason = _result(item, lab)
    (evidence / file).write_text(f"{status} {item.name}\n{reason}\n\n{details()}", encoding="utf-8")
    short = " ".join(reason.strip().split("\n")[-1].split())[:220]
    line = "\t".join([status, item.name, file, short]).rstrip()
    print(line, flush=True)
    return line
