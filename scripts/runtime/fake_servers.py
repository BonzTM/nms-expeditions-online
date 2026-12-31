"""The fake DNS and game servers for scripts/verify-no-bundle.sh. It says "ready" and runs until its container ends."""

import threading
from pathlib import Path

import fakes

for address in (fakes.FIRST_DNS, fakes.SECOND_DNS):
    fakes.FakeDNS(address)
fakes.FakeUpstream(Path("/tmp/keys"))
print("ready", flush=True)
threading.Event().wait()
