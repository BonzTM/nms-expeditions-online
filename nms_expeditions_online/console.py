"""Console output that cannot stop the program or carry foreign control characters."""

MAX_LINE = 300


def say(text: str = "") -> None:
    """Print text and flush, so that a pipe sees it at once.

    A closed terminal (SIGHUP) makes every print fail. The cleanup must continue then, so the failure is ignored.
    """
    try:
        print(text, flush=True)
    except (OSError, ValueError):
        pass


def clean(text: str) -> str:
    """Return text from a file or the network as one printable line of limited length."""
    printable = "".join(c if c.isprintable() else "?" for c in text[: MAX_LINE + 1])
    return printable if len(printable) <= MAX_LINE else printable[:MAX_LINE] + "..."


def log(text: str) -> None:
    """Print one line that can contain text from the network."""
    say("  " + clean(text))
