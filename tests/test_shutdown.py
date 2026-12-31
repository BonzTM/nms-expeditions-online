"""Signals at the worst moments. The criteria are in specs/0001-release-1-1-3.md."""

import os
import signal
import subprocess
import sys

import pytest

pytestmark = pytest.mark.skipif(os.name == "nt", reason="POSIX signals")

LATE_SIGNAL = """
import signal, threading, time
from nms_expeditions_online.prompts import Prompts
from nms_expeditions_online.shutdown import StopSignals

signals = StopSignals()
signals.install()

def send():
    time.sleep(0.3)
    signal.pthread_kill(threading.get_ident(), signal.{name})

threading.Thread(target=send).start()
Prompts(signals).{method}
print("back in the program", flush=True)
"""


@pytest.mark.parametrize("method", ['ask("Choice: ")', "wait_for_enter()"])
@pytest.mark.parametrize("name", ["SIGTERM", "SIGHUP"])
def test_ac16_a_signal_that_does_not_interrupt_the_read_still_ends_it(name, method):
    """The other thread receives the signal, so the read continues, as after a signal just before the read."""
    process = subprocess.Popen(
        [sys.executable, "-c", LATE_SIGNAL.format(name=name, method=method)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
    )
    try:
        assert process.wait(5) == 128 + getattr(signal, name)
    finally:
        process.kill()
        process.communicate()


def test_a_typed_answer_survives_the_wake_timer():
    script = (
        "from nms_expeditions_online.prompts import Prompts, StopSignals\n"
        "print(repr(Prompts(StopSignals()).ask('? ')))"
    )
    process = subprocess.Popen([sys.executable, "-c", script], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    process.stdin.write("ans")
    process.stdin.flush()
    with pytest.raises(subprocess.TimeoutExpired):
        process.wait(0.8)
    assert process.communicate("wer\n", timeout=5)[0] == "? 'answer'\n"
