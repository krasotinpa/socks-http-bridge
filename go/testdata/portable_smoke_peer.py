"""Disposable Windows CI Upstream and HTTP origin; run in a fresh scratch folder.

The loopback fixtures sit beside this script (go/testdata). The stop file
belongs to this job only; keeping both sockets open across steps prevents
port reuse.
"""

import time
from pathlib import Path

from fake_upstream import FakeUpstream
from targets import RecordingHttpTarget

if __name__ == "__main__":
    with RecordingHttpTarget(b"portable-smoke-ok") as origin, FakeUpstream(origin.address) as up:
        ready = Path("port.tmp")
        ready.write_text(str(up.address[1]), encoding="ascii")
        ready.replace("port")
        while not Path("stop").exists():
            time.sleep(0.1)
