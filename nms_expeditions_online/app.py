"""The text menu."""

import argparse
import sys
from collections.abc import Callable, Sequence
from pathlib import Path

from nms_expeditions_online import hosts
from nms_expeditions_online.console import clean, say
from nms_expeditions_online.expedition import Expedition, Scan
from nms_expeditions_online.platform_utils import get_app_dir, is_windows, require_admin
from nms_expeditions_online.prompts import Prompts, clear_screen
from nms_expeditions_online.proxy_server import ProxyServer, StartError
from nms_expeditions_online.selection import ExpeditionPicker
from nms_expeditions_online.self_test import SelfTestResult, run_self_test
from nms_expeditions_online.shutdown import StopSignals, watch_console
from nms_expeditions_online.trust_store import TrustStore, system_trust_store

LINE = "=" * 50
MAX_REFUSED = 5
# How long a later start waits for the port of the run before.
REBIND_TIMEOUT = 5.0


class App:
    """The menu of one session. The parameters after the argument exist for the tests."""

    def __init__(
        self,
        argument: Path | None = None,
        *,
        app_dir: Path | None = None,
        make_proxy: Callable[[Expedition], ProxyServer] = ProxyServer,
        self_test: Callable[[ProxyServer], SelfTestResult] = run_self_test,
        trust_store: TrustStore | None = None,
    ) -> None:
        self._signals = StopSignals()
        self._prompts = Prompts(self._signals)
        self._app_dir = app_dir or Path(get_app_dir())
        self._picker = ExpeditionPicker(self._app_dir, self._prompts, argument)
        self._make_proxy = make_proxy
        self._self_test = self_test
        self._trust_store = trust_store or system_trust_store()
        self._proxy: ProxyServer | None = None
        self._console_handler: object = None

    def run(self) -> None:
        """Show the menu until the user leaves or a signal ends the program."""
        self._signals.install()
        self._console_handler = watch_console(self._stop_proxy)  # Windows calls it, so it must stay alive
        try:
            self._menu()
        except KeyboardInterrupt:
            say()
        finally:
            self._signals.hold()
            self._remind_of_redirects()
            say("Goodbye!")

    def _menu(self) -> None:
        actions = {"1": self._install, "2": self._run, "3": self._uninstall}
        while True:  # each round reads one answer, and the end of the input ends the loop
            self._title()
            self._print_status()
            say("  1. Install (set up hosts file)")
            say("  2. Run (start proxy server)")
            say("  3. Uninstall (restore hosts file)")
            say("  4. Exit")
            say()
            choice = self._prompts.ask("Choice: ")
            if choice is None or choice == "4":
                return
            if choice in actions:
                actions[choice]()

    def _title(self, section: str = "") -> None:
        clear_screen()
        say(f"{LINE}\n   NMS Expeditions Online\n{LINE}\n")
        if section:
            say(f"--- {section} ---\n")

    def _print_status(self) -> None:
        say(f"  Hosts file: {_hosts_status()}")
        found = self._picker.scan()
        self._print_refused(found)
        expedition = self._picker.pick(found)
        if expedition:
            say(f"  Expedition:  {_describe(expedition)}")
        else:
            say(f"  Expedition:  {'No file selected' if found.valid else 'No usable JSON file found'}")
        say()

    def _print_refused(self, found: Scan) -> None:
        for path, reason in found.refused[:MAX_REFUSED]:
            say(f"  Not used:    {clean(path.name)}: {clean(reason)}")
        if len(found.refused) > MAX_REFUSED:
            say(f"  ... and {len(found.refused) - MAX_REFUSED} more")

    def _find_expedition(self) -> Expedition | None:
        """Return the expedition, or explain what is missing."""
        found = self._picker.scan()
        expedition = self._picker.pick(found)
        if expedition or found.valid:
            return expedition
        say("No usable expedition JSON file found!\n")
        self._print_refused(found)
        say("Download your expedition from:")
        say("  https://cwmonkey.github.io/nms-expeditions/\n")
        say("Place the downloaded JSON file in:")
        say(f"  {self._app_dir}\n")
        return None

    def _install(self) -> None:
        self._title("Install")
        expedition = self._find_expedition()
        if expedition is None:
            self._prompts.pause()
            return
        say(f"Expedition: {_describe(expedition)}\n")
        say("This will modify your system hosts file to redirect")
        say("No Man's Sky API traffic through the local proxy.\n")
        say("The following entries will be added:\n")
        for entry in hosts.HOSTS_ENTRIES:
            say(f"  {entry}")
        say()
        answer = self._prompts.ask("Continue? (y/n): ")
        if answer is None or answer.lower() != "y":
            return
        # The installation also repairs the file mode, so it runs even when the redirects are there.
        success = "Already installed." if hosts.is_installed() else "Hosts file updated successfully."
        self._change_hosts(hosts.install, success)
        self._prompts.pause()

    def _uninstall(self) -> None:
        self._title("Uninstall")
        if hosts.is_installed() or hosts.has_leftover_redirects():
            self._uninstall_redirects()
        else:
            # This also names a damaged block that has no redirect left.
            self._change_hosts(hosts.uninstall, "Not currently installed.", removes_certificate=True)
        self._prompts.pause()

    def _uninstall_redirects(self) -> None:
        say("!!! WARNING !!!\n")
        say("If you are in the middle of an expedition, uninstalling")
        say("will prevent you from continuing that expedition save.")
        say("Your expedition progress will be LOST.\n")
        say("Make sure you have completed or abandoned your expedition")
        say("before uninstalling.\n")
        answer = self._prompts.ask("Type 'uninstall' to confirm: ")
        if answer is None or answer.lower() != "uninstall":
            say("\nUninstall cancelled.\n")
            return
        self._change_hosts(hosts.uninstall, "Hosts file restored successfully.", removes_certificate=True)

    def _change_hosts(
        self, change: Callable[[], str | None], success: str, *, removes_certificate: bool = False
    ) -> None:
        """Change the hosts file without an interruption.

        The uninstallation also removes a certificate that a crash left. The installation does not, because another
        copy of this program can run and use its certificate.
        """
        self._signals.hold()
        problem = change()
        certificate_problem = self._trust_store.remove() if removes_certificate else None
        say(f"\nERROR: {problem}\n" if problem else f"\n{success}\n")
        if certificate_problem:
            say(f"ERROR: {certificate_problem}\n")
        self._signals.release()

    def _make_hosts_readable(self) -> None:
        """Repair the file mode that version 1.1.2 and older left. The game runs without root rights."""
        problem = hosts.ensure_readable()
        if problem:
            say(f"WARNING: {problem}\nThe game may not see the redirects.\n")

    def _run(self) -> None:
        self._title("Start Proxy")
        if not hosts.is_installed():
            say("Hosts file not installed. Please install first.\n")
        else:
            expedition = self._find_expedition()
            if expedition:
                self._make_hosts_readable()
                self._run_proxy(expedition)
        self._prompts.pause()

    def _run_proxy(self, expedition: Expedition) -> None:
        """Run until Enter, Ctrl+C or a signal, and stop the proxy in each case."""
        say("Starting proxy server...\n")
        # Windows can keep the port busy while a connection of the last run is open, also for a new process.
        bind_timeout = REBIND_TIMEOUT if is_windows() else 0.0
        try:
            self._proxy = self._make_proxy(expedition)
            self._proxy.start(bind_timeout=bind_timeout)
            self._report(self._self_test(self._proxy))
            say("\nPress Enter to stop the proxy...\n")
            self._prompts.wait_for_enter()
            self._signals.hold()
        except (StartError, OSError) as error:
            say(f"\nERROR: {error}\n")
        except KeyboardInterrupt:
            say()
        finally:
            self._signals.hold()
            self._stop_proxy()
            self._proxy = None
            self._remind_of_redirects()
        self._signals.release()

    def _report(self, result: SelfTestResult) -> None:
        """Print the result of the self-test. Only a good result invites the user to start the game."""
        for problem in result.problems:
            say(f"\n  PROBLEM: {_indent(problem)}")
        for warning in result.warnings:
            say(f"\n  WARNING: {_indent(warning)}")
        say(f"\n{LINE}\n  Proxy is running!")
        if result.problems:
            say("  The self-test FAILED. The game will probably not get the expedition.")
            say("  Stop the proxy and fix the problems above.")
        else:
            say("  Self-test passed: /season returns your expedition.")
            if result.warnings:
                say("  But a real server has a problem. If the game shows no expedition, try again later.")
            else:
                say("  Launch No Man's Sky and enjoy your expedition.")
        say(LINE)

    def _stop_proxy(self) -> None:
        """Stop the proxy. The console handler of Windows also calls this, from its own thread."""
        proxy = self._proxy
        if proxy is None:
            return
        say("Stopping proxy...")
        problem = proxy.stop()
        say(f"\nERROR: {problem}\n" if problem else "Proxy stopped.\n")

    def _remind_of_redirects(self) -> None:
        if hosts.is_installed() or hosts.has_leftover_redirects():
            say("The hosts file redirects are still active.")
            say("The online features of the game stay offline until you run the proxy again or uninstall.\n")


def _hosts_status() -> str:
    if hosts.is_installed():
        return "INSTALLED"
    return "DAMAGED, select 1" if hosts.has_leftover_redirects() else "Not installed"


def _describe(expedition: Expedition) -> str:
    return f"{clean(expedition.path.name)} (SeasonId={expedition.season_id})"


def _indent(text: str) -> str:
    return text.replace("\n", "\n    ")


def _parse_arguments(argv: Sequence[str]) -> Path | None:
    parser = argparse.ArgumentParser(
        prog="nms-expeditions-online", description="Play old No Man's Sky expeditions online."
    )
    parser.add_argument("expedition", nargs="?", type=Path, help="the expedition JSON file to use")
    path: Path | None = parser.parse_args(argv).expedition
    return path


def main() -> None:
    """Run the program. It needs root or administrator rights."""
    argument = _parse_arguments(sys.argv[1:])
    require_admin()
    # A file name can contain characters that the console cannot show.
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure:
            reconfigure(errors="backslashreplace")
    App(argument).run()
