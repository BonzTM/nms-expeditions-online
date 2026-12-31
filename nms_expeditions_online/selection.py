"""Choose the expedition file of a session."""

from pathlib import Path

from nms_expeditions_online.console import clean, say
from nms_expeditions_online.expedition import Expedition, Scan, json_files, scan
from nms_expeditions_online.prompts import Prompts


class ExpeditionPicker:
    """Finds the usable file. With several files it asks once and keeps the answer for the session."""

    def __init__(self, app_dir: Path, prompts: Prompts, argument: Path | None = None) -> None:
        self._app_dir = app_dir
        self._prompts = prompts
        self._argument = argument
        self._answer: Path | None = None

    def scan(self) -> Scan:
        """Read the files again, because the user can add one while the menu is open."""
        return scan([self._argument] if self._argument else json_files(self._app_dir))

    def pick(self, found: Scan) -> Expedition | None:
        """Return the file to use, or None when there is none or the user gave no answer."""
        if len(found.valid) == 1:
            return found.valid[0]
        for expedition in found.valid:
            if expedition.path == self._answer:
                return expedition
        chosen = self._ask(found.valid) if found.valid else None
        if chosen is not None:
            self._answer = chosen.path
        return chosen

    def _ask(self, choices: list[Expedition]) -> Expedition | None:
        say("Several expedition files found:")
        for number, expedition in enumerate(choices, 1):
            say(f"  {number}. {clean(expedition.path.name)} (SeasonId={expedition.season_id})")
        while True:  # each round reads one answer, and the end of the input ends the loop
            answer = self._prompts.ask(f"\nSelect expedition file (1-{len(choices)}): ")
            if answer is None:
                return None
            if answer.isdecimal() and 1 <= int(answer) <= len(choices):
                return choices[int(answer) - 1]
            say("Type one of the numbers.")
