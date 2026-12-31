"""Read, check and find expedition files."""

import json
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any, NoReturn

MAX_FILE_SIZE = 10 * 1024 * 1024


class ExpeditionError(Exception):
    """The file is not a usable expedition file. The text is the reason."""


@dataclass(frozen=True)
class Expedition:
    """A checked expedition file. The body is what the game receives."""

    path: Path
    season_id: int
    body: bytes
    season_hash: Any
    start_time: Any
    end_time: Any


@dataclass(frozen=True)
class Scan:
    """The usable files, and each other file with the reason."""

    valid: list[Expedition]
    refused: list[tuple[Path, str]]


def _refuse_constant(name: str) -> NoReturn:
    raise ValueError(f"{name} is not a JSON number")


def _read_text(path: Path) -> str:
    if not path.is_file():
        raise ExpeditionError("not a file" if path.exists() else "the file does not exist")
    with open(path, "rb") as file:
        data = file.read(MAX_FILE_SIZE + 1)
    if len(data) > MAX_FILE_SIZE:
        raise ExpeditionError("larger than 10 MiB")
    # utf-8-sig also accepts a file without a byte order mark.
    return data.decode("utf-8-sig")


def load_expedition(path: Path) -> Expedition:
    """Read and check one file. Raise ExpeditionError with the reason when it is not usable."""
    try:
        data = json.loads(_read_text(path), parse_constant=_refuse_constant)
    except OSError as error:
        raise ExpeditionError(f"cannot read it: {error.strerror or error}") from error
    except (ValueError, RecursionError) as error:
        raise ExpeditionError(f"not valid JSON: {error}") from error
    if not isinstance(data, dict):
        raise ExpeditionError("the JSON is not an object")
    season_id = data.get("SeasonId")
    if not isinstance(season_id, int) or isinstance(season_id, bool):
        raise ExpeditionError("it has no integer SeasonId")
    return Expedition(
        path=path,
        season_id=season_id,
        body=json.dumps(data, separators=(",", ":")).encode("utf-8"),
        season_hash=data.get("Hash", 99999999),
        start_time=data.get("StartTimeUTC", 0),
        end_time=data.get("EndTimeUTC", 0),
    )


def json_files(directory: Path) -> list[Path]:
    """Return the JSON files of a directory in a stable order. The case of the extension does not matter."""
    try:
        return sorted(path for path in directory.iterdir() if path.suffix.lower() == ".json" and not path.is_dir())
    except OSError:
        return []


def scan(paths: Sequence[Path]) -> Scan:
    """Load each file and keep the reason for each file that is not usable."""
    result = Scan([], [])
    for path in paths:
        try:
            result.valid.append(load_expedition(path))
        except ExpeditionError as error:
            result.refused.append((path, str(error)))
    return result
