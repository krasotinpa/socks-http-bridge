"""Drive the packaged bridge-tray.exe in isolated Windows CI (issue #78).

Hosted-CI only: launches the extracted candidate EXE and drives its real
tray menu and Settings dialog through Win32 messages - the product has no
headless CLI and none is added. The tunnel/settings/guard scenarios refuse to
start unless CI=true and a private BRIDGE_MUTEX_NAME is set (require_hosted):
without them the launches would compete with a live tray on a developer
desktop for the default mutex. verify/public touch no process and stay usable
locally, and the report they stage never claims PASS without a verified
digest, every scenario's explicit completion line and a successful job.

Subcommands: tunnel, settings, guard (hosted-only), plus verify (checksum
gate) and public (stage the allowlisted SHA-256 + report for upload). Each
scenario uses disposable directories,
in-process loopback fixtures (tests/fake_upstream.py, tests/targets.py),
ephemeral ports and the private BRIDGE_MUTEX_NAME inherited from the job.
Every launch re-verifies the EXE SHA-256 against the candidate identity.
ASCII evidence lines go to --evidence and stdout.
"""

import argparse
import ctypes
import hashlib
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import time
from collections.abc import Iterable
from pathlib import Path

# Reuse the Python edition's hermetic fixtures instead of duplicating them.
sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "tests"))
from fake_upstream import FakeUpstream
from targets import EchoTarget, RecordingHttpTarget

# --- Pure helpers (unit-tested headlessly in go/tests) ---

def menu_ids(listener_count: int) -> dict[str, int]:
    """Tray command IDs for a launch with listener_count Listeners.

    main.go builds: state item (1), one disabled row per initial
    diagnostic (listener_count listeners + 1 upstream), a separator,
    then Start, Stop, Settings, Exit IP Test, Open Log, About, Exit.
    fyne.io/systray assigns sequential IDs in creation order (pinned by
    go.mod); later diagnostic rows only append IDs, so these command IDs
    stay stable for the process lifetime.
    """
    base = 1 + (listener_count + 1) + 1  # state + rows + separator
    return {"start": base + 1, "stop": base + 2, "settings": base + 3,
            "exit_ip": base + 4, "open_log": base + 5, "about": base + 6,
            "exit": base + 7}


_STATE_RE = re.compile(r"Bridge State: (\w+);")


def last_bridge_state(log_text: str) -> str | None:
    """The most recent Bridge State logged, or None before the first probe."""
    matches = _STATE_RE.findall(log_text)
    return matches[-1] if matches else None


def http_request(host: str) -> bytes:
    """Absolute-form GET the Listener forwards through the Upstream."""
    return (f"GET http://{host}/ HTTP/1.1\r\nHost: {host}\r\n"
            "Connection: close\r\n\r\n").encode("ascii")


# --- Win32 message automation (hosted Windows CI only) ---

WM_COMMAND = 0x0111
WM_SETTEXT = 0x000C
WM_CLOSE = 0x0010
BM_CLICK = 0x00F5
LISTENERS_ID = 101
UPSTREAM_ID = 102
APPLY_ID = 1
CANCEL_ID = 2
STATIC_ID = 0xFFFF
YES_ID = 6
NO_ID = 7

_U32 = None


def u32():
    """Lazy user32 with prototypes set once (Windows-only at call time)."""
    global _U32
    if _U32 is None:
        lib = ctypes.WinDLL("user32", use_last_error=True)
        lib.FindWindowExW.restype = ctypes.c_void_p
        lib.FindWindowExW.argtypes = ([ctypes.c_void_p] * 2
                                      + [ctypes.c_wchar_p] * 2)
        lib.GetWindowThreadProcessId.argtypes = [
            ctypes.c_void_p, ctypes.POINTER(ctypes.c_ulong)]
        lib.GetWindowThreadProcessId.restype = ctypes.c_ulong
        lib.PostMessageW.argtypes = [ctypes.c_void_p, ctypes.c_uint,
                                     ctypes.c_void_p, ctypes.c_void_p]
        lib.PostMessageW.restype = ctypes.c_bool
        lib.SendMessageW.argtypes = [ctypes.c_void_p, ctypes.c_uint,
                                     ctypes.c_void_p, ctypes.c_void_p]
        lib.SendMessageW.restype = ctypes.c_void_p
        lib.GetDlgItem.argtypes = [ctypes.c_void_p, ctypes.c_int]
        lib.GetDlgItem.restype = ctypes.c_void_p
        lib.GetWindowTextLengthW.argtypes = [ctypes.c_void_p]
        lib.GetWindowTextLengthW.restype = ctypes.c_int
        lib.GetWindowTextW.argtypes = [ctypes.c_void_p, ctypes.c_wchar_p,
                                       ctypes.c_int]
        lib.GetWindowTextW.restype = ctypes.c_int
        lib.IsWindow.argtypes = [ctypes.c_void_p]
        lib.IsWindow.restype = ctypes.c_bool
        _U32 = lib
    return _U32


def windows_of_class(pid: int, cls: str) -> list[int]:
    """Top-level windows of a class owned by pid (hidden ones included)."""
    lib = u32()
    found: list[int] = []
    prev = None
    while True:
        h = lib.FindWindowExW(None, prev, cls, None)
        if not h:
            break
        owner = ctypes.c_ulong()
        lib.GetWindowThreadProcessId(h, ctypes.byref(owner))
        if owner.value == pid:
            found.append(h)
        prev = h
    return found


def tray_window(pid: int) -> int | None:
    ws = windows_of_class(pid, "SystrayClass")
    return ws[0] if ws else None


def settings_dialog(pid: int) -> int | None:
    # The Settings dialog has the Listeners edit (101); MessageBoxes do not.
    for h in windows_of_class(pid, "#32770"):
        if u32().GetDlgItem(h, LISTENERS_ID):
            return h
    return None


def message_boxes(pid: int) -> list[int]:
    return [h for h in windows_of_class(pid, "#32770")
            if not u32().GetDlgItem(h, LISTENERS_ID)]


def window_text(h: int) -> str:
    lib = u32()
    n = lib.GetWindowTextLengthW(h)
    buf = ctypes.create_unicode_buffer(n + 1)
    lib.GetWindowTextW(h, buf, n + 1)
    return buf.value


def control_text(h: int, control_id: int) -> str | None:
    ctl = u32().GetDlgItem(h, control_id)
    return window_text(ctl) if ctl else None


def set_control_text(h: int, control_id: int, text: str) -> None:
    ctl = u32().GetDlgItem(h, control_id)
    buf = ctypes.create_unicode_buffer(text)
    u32().SendMessageW(ctl, WM_SETTEXT, 0, ctypes.cast(buf, ctypes.c_void_p))


def post_click(h: int, control_id: int) -> None:
    # Post (not send): Apply opens a modal confirmation on the dialog
    # thread; a synchronous send would block this driver before it can
    # answer the box.
    ctl = u32().GetDlgItem(h, control_id)
    u32().PostMessageW(ctl, BM_CLICK, 0, 0)


def post_close(h: int) -> None:
    u32().PostMessageW(h, WM_CLOSE, 0, 0)


def click_menu(pid: int, item_id: int) -> None:
    h = tray_window(pid)
    if not h:
        raise RuntimeError(f"no tray window for pid {pid}")
    u32().PostMessageW(h, WM_COMMAND, item_id, 0)


# --- Timing, state and traffic helpers ---

def wait_for(desc: str, fn, timeout: float = 60.0, interval: float = 0.25):
    deadline = time.monotonic() + timeout
    while True:
        value = fn()
        if value:
            return value
        if time.monotonic() > deadline:
            raise TimeoutError(f"timed out waiting for {desc}")
        time.sleep(interval)


def read_log(directory: Path) -> str:
    p = directory / "bridge.log"
    return p.read_text(encoding="utf-8", errors="replace") if p.exists() else ""


def write_config(directory: Path, listeners: list[str], upstream: str) -> None:
    (directory / "config.json").write_text(
        json.dumps({"listeners": listeners, "upstream": upstream}, indent=2)
        + "\n", encoding="ascii")


def config_listeners(directory: Path) -> list[str]:
    return json.loads((directory / "config.json").read_text())["listeners"]


def wait_state(directory: Path, proc, state: str, timeout: float = 60.0) -> None:
    def check():
        if proc.poll() is not None:
            raise RuntimeError(
                f"tray exited early (code {proc.returncode}) waiting for {state}")
        return last_bridge_state(read_log(directory)) == state or None
    wait_for(f"Bridge State {state}", check, timeout)


def reserve_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


def port_open(addr: tuple[str, int]) -> bool:
    try:
        s = socket.create_connection(addr, timeout=2)
    except OSError:
        return False
    s.close()
    return True


def http_get(addr: tuple[str, int], host: str) -> bytes:
    s = socket.create_connection(addr, timeout=10)
    try:
        s.sendall(http_request(host))
        data = b""
        while True:
            chunk = s.recv(65536)
            if not chunk:
                break
            data += chunk
        return data
    finally:
        s.close()


def connect_tunnel(addr: tuple[str, int], host_port: str) -> socket.socket:
    s = socket.create_connection(addr, timeout=10)
    s.sendall(f"CONNECT {host_port} HTTP/1.1\r\nHost: {host_port}\r\n\r\n"
              .encode("ascii"))
    head = b""
    while b"\r\n\r\n" not in head:
        chunk = s.recv(65536)
        if not chunk:
            raise RuntimeError("CONNECT closed before response head")
        head += chunk
    if not head.startswith(b"HTTP/1.1 200"):
        raise RuntimeError(f"CONNECT failed: {head!r}")
    s.settimeout(10)
    return s


def exchange(s: socket.socket, payload: bytes) -> bytes:
    s.sendall(payload)
    got = b""
    while len(got) < len(payload):
        chunk = s.recv(65536)
        if not chunk:
            break
        got += chunk
    return got


def tunnel_dropped(s: socket.socket, timeout: float = 10.0) -> bool:
    """True only on EOF or an actual closure/reset of the Tunnel socket.

    A recv timeout means the socket is still OPEN but idle - that is not a
    drop, so it returns False (TimeoutError is an OSError subclass and must
    be caught before the general OSError branch).
    """
    s.settimeout(timeout)
    try:
        return s.recv(65536) == b""
    except TimeoutError:
        return False
    except OSError:
        return True


def launch(exe: Path, cwd: Path) -> subprocess.Popen:
    return subprocess.Popen([str(exe)], cwd=str(cwd),
                            stdout=subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL)


def verify_exe(exe: Path, expected_sha256: str) -> str:
    actual = hashlib.sha256(exe.read_bytes()).hexdigest()
    if actual != expected_sha256.lower():
        raise RuntimeError(
            f"EXE identity mismatch: {exe} sha256 {actual} != candidate "
            f"{expected_sha256}")
    return actual


class ChecksumError(Exception):
    """The candidate ZIP does not match its SHA-256 sidecar."""


def verify_zip(zip_path: Path, sidecar_path: Path) -> str:
    """Verify a candidate ZIP against its .sha256 sidecar; return the digest.

    The sidecar is '<digest>  <zip name>' (sha256sum format). Reject a
    missing/unreadable sidecar, a name that does not match the archive,
    or any digest mismatch (a corrupted archive or a mismatched sidecar).
    This is the gate CI runs before extracting or launching the candidate.
    """
    try:
        digest, name = sidecar_path.read_text(encoding="utf-8").split()
    except (OSError, ValueError) as exc:
        raise ChecksumError(f"cannot read sidecar {sidecar_path}: {exc}") from exc
    if name != zip_path.name:
        raise ChecksumError(
            f"sidecar names {name!r}, not the archive {zip_path.name!r}")
    actual = hashlib.sha256(zip_path.read_bytes()).hexdigest()
    if actual != digest.lower():
        raise ChecksumError(
            f"checksum mismatch for {zip_path.name}: sidecar {digest}, "
            f"archive {actual}")
    return actual


# Review decision (#78): the PUBLIC workflow artifact may carry ONLY the
# candidate SHA-256 and a test report (revision + outcome). The exact ZIP/EXE
# and any raw Config/log/evidence never go to a public artifact, release or
# tag; they reach #79 only through an approved PRIVATE transfer that a trusted
# acceptance run retains before its runner exits, verified against the report
# digest. This allowlist is the guard: nothing else is staged for upload.
PUBLIC_EVIDENCE_ALLOWLIST = ("candidate-sha256.txt", "test-report.txt")

SCENARIOS = ("tunnel", "settings", "guard")

_SHA256_RE = re.compile(r"[0-9a-f]{64}")


def select_public_evidence(names: Iterable[str]) -> list[str]:
    """Return only the allowlisted public evidence filenames (digest+report)."""
    return sorted({Path(n).name for n in names} & set(PUBLIC_EVIDENCE_ALLOWLIST))


def completion_note(scenario: str) -> str:
    """The exact note a scenario writes last; PASS requires it verbatim."""
    return f"scenario {scenario} complete"


def scenario_outcome(scenario: str, text: str | None) -> str:
    """One scenario's outcome: PASS, SKIP, FAIL, INCOMPLETE or MISSING.

    PASS needs the exact completion line this scenario writes last, so a
    truncated or aborted log (PASS notes, no completion) cannot pass - the
    older rule (no "FAIL:" -> PASS) called that a pass. A FAIL line wins over
    completion. SKIP marks a check the runner could not observe (the guard
    MessageBox) and is never PASS. Absent evidence is MISSING.
    """
    if text is None:
        return "MISSING"
    lines = text.splitlines()
    if any(line.startswith("FAIL:") for line in lines):
        return "FAIL"
    if f"PASS: {completion_note(scenario)}" not in lines:
        return "INCOMPLETE"
    if any(line.startswith("SKIP:") for line in lines):
        return "SKIP"
    return "PASS"


def overall_status(outcomes: dict[str, str], job_status: str | None) -> str:
    """The honest verdict for the whole Windows gate, not just the scenarios.

    The three driver scenarios are only part of the job: a failed checksum,
    launch, folder-move, update or contention step fails the job while the
    scenarios may still pass, so the job status is part of the verdict. A
    skipped check, an unreadable job status or any missing/incomplete log is
    never reported as PASS.
    """
    values = set(outcomes.values())
    if values & {"FAIL", "MISSING", "INCOMPLETE"}:
        return "FAIL"
    if not job_status:
        return "UNVERIFIED (no Windows job status supplied)"
    if job_status != "success":
        return f"FAIL (Windows job status: {job_status})"
    if "SKIP" in values:
        return "INCOMPLETE (a scenario skipped an unobservable check)"
    return "PASS"


def _as_digest(value: str | None, missing: str) -> str:
    """The digest when it is a real SHA-256, else an explicit unavailability.

    An absent, truncated or non-hex value must never be printed as if it were
    a verified digest (an early failure or an unmatched sidecar).
    """
    if value and _SHA256_RE.fullmatch(value.strip().lower()):
        return value.strip().lower()
    return f"UNAVAILABLE ({missing})"


def build_report(outcomes: dict[str, str], revision: str | None,
                 zip_name: str | None, zip_sha256: str | None,
                 exe_sha256: str | None,
                 job_status: str | None) -> tuple[str, str]:
    """The public report text plus the overall verdict it states."""
    overall = overall_status(outcomes, job_status)
    counts = {state: sum(1 for v in outcomes.values() if v == state)
              for state in ("PASS", "SKIP", "FAIL", "INCOMPLETE", "MISSING")}
    zip_digest = _as_digest(
        zip_sha256, "checksum gate did not verify a candidate")
    lines = [
        "Socks HTTP Bridge portable candidate - public test report (#78)",
        f"revision: {revision or 'UNAVAILABLE (no revision supplied)'}",
        f"candidate zip: {zip_name or 'UNAVAILABLE (no candidate built)'}",
        f"candidate zip sha256: {zip_digest}",
        "extracted exe sha256: "
        + _as_digest(exe_sha256, "candidate EXE not identified"),
        f"windows job status: {job_status or 'UNKNOWN (not supplied)'}",
        "",
        "driver scenarios (packaged EXE):",
        *[f"  {name}: {state}" for name, state in outcomes.items()],
        "",
        (f"coverage: {counts['PASS']}/{len(outcomes)} scenarios fully passed "
         f"(skipped {counts['SKIP']}, failed {counts['FAIL']}, "
         f"incomplete {counts['INCOMPLETE']}, missing {counts['MISSING']})"),
        f"overall: {overall}",
        "",
        "The exact candidate bytes are NOT published here. A trusted acceptance",
        "run must retain them in an approved private destination before its",
        "runner exits; #79 verifies that archive against the candidate zip",
        "sha256 above before release. Never substitute a different-digest",
        "archive or publish the candidate in CI.",
    ]
    return "\n".join(lines) + "\n", overall


def stage_public_evidence(out_dir: Path, revision: str | None,
                          zip_name: str | None, zip_sha256: str | None,
                          exe_sha256: str | None, evidence_dir: Path,
                          job_status: str | None = None,
                          ) -> tuple[list[str], str]:
    """Write ONLY the allowlisted public files; return them and the verdict.

    The report is always produced and always states each scenario's real
    outcome and the Windows job status. The digest sidecar is written only for
    a real SHA-256, so an early pipeline failure (nothing built or verified)
    yields a report-only artifact instead of a plausible-looking digest. Any
    other file in out_dir is removed first: a stale digest from an earlier run
    must never ride along into the upload.
    """
    outcomes = {}
    for scenario in SCENARIOS:
        path = Path(evidence_dir or ".") / f"{scenario}.txt"
        text = (path.read_text(encoding="utf-8", errors="replace")
                if path.is_file() else None)
        outcomes[scenario] = scenario_outcome(scenario, text)
    report, overall = build_report(outcomes, revision, zip_name, zip_sha256,
                                   exe_sha256, job_status)
    label = (zip_name or "").strip()
    digest = _as_digest(zip_sha256, "checksum gate did not verify a candidate")
    artifacts = {"test-report.txt": report}
    if label and not digest.startswith("UNAVAILABLE"):
        artifacts["candidate-sha256.txt"] = f"{digest}  {label}\n"
    selected = select_public_evidence(artifacts)
    if "test-report.txt" not in selected or not (
            set(selected) <= set(PUBLIC_EVIDENCE_ALLOWLIST)):
        raise AssertionError("public evidence allowlist violated")
    out = Path(out_dir)
    out.mkdir(parents=True, exist_ok=True)
    for entry in out.iterdir():
        if entry.name in selected:
            continue
        if entry.is_dir():
            shutil.rmtree(entry)
        else:
            entry.unlink()
    for name in selected:
        # LF regardless of platform: candidate-sha256.txt is sha256sum format
        # and the report is diffable across runs.
        (out / name).write_text(artifacts[name], encoding="ascii",
                                newline="\n")
    return selected, overall


class Evidence:
    """ASCII pass/fail lines mirrored to stdout and the artifact file."""

    def __init__(self, path: str) -> None:
        self.path = Path(path)
        self.path.parent.mkdir(parents=True, exist_ok=True)
        self.lines: list[str] = []

    def _write(self, line: str) -> None:
        self.lines.append(line)
        print(line, flush=True)
        self.path.write_text("\n".join(self.lines) + "\n", encoding="ascii")

    def note(self, msg: str) -> None:
        self._write(f"PASS: {msg}")

    def fail(self, msg: str) -> None:
        self._write(f"FAIL: {msg}")

    def skip(self, msg: str) -> None:
        # A check this runner could not observe: reported, never as PASS.
        self._write(f"SKIP: {msg}")


# --- Scenarios (refuse to start unless require_hosted() passes) ---

def scenario_tunnel(args, ev: Evidence) -> None:
    d = Path(args.dir)
    verify_exe(d / "bridge-tray.exe", args.exe_sha256)
    cwd = d.parent / (d.name + "-cwd")
    cwd.mkdir(exist_ok=True)
    with RecordingHttpTarget(b"portable-tunnel-http-ok") as origin, \
            EchoTarget() as echo, \
            FakeUpstream(origin.address,
                         routes={"tunnel.invalid": echo.address}) as up:
        # A plain socket (no SO_REUSEADDR) holds one port so the Go
        # Listener cannot bind it: Go sets no SO_REUSEADDR on Windows.
        taker = socket.socket()
        taker.bind(("127.0.0.1", 0))
        taker.listen(1)
        held = taker.getsockname()[1]
        healthy = reserve_port()
        write_config(d, [f"127.0.0.1:{healthy}", f"127.0.0.1:{held}"],
                     f"127.0.0.1:{up.address[1]}")
        ids = menu_ids(2)
        p = launch(d / "bridge-tray.exe", cwd)
        socks: list[socket.socket] = []
        try:
            wait_state(d, p, "Degraded")
            assert port_open(("127.0.0.1", healthy))
            ev.note(f"partial bind: {healthy} serving, {held} held -> Degraded")
            resp = http_get(("127.0.0.1", healthy), "fixture.invalid")
            assert b"portable-tunnel-http-ok" in resp, resp
            assert any(r.atyp == 3 and r.host == b"fixture.invalid"
                       for r in up.requests)
            ev.note("ordinary HTTP forwarded via SOCKS5 ATYP=3 remote DNS "
                    "(fixture.invalid never resolves locally)")
            t = connect_tunnel(("127.0.0.1", healthy), "tunnel.invalid:443")
            socks.append(t)
            assert exchange(t, b"tunnel-ping-1") == b"tunnel-ping-1"
            assert any(r.atyp == 3 and r.host == b"tunnel.invalid"
                       and r.port == 443 for r in up.requests)
            ev.note("CONNECT tunnel to tunnel.invalid:443 via ATYP=3; "
                    "bidirectional echo")
            time.sleep(12)  # span at least one 10 s probe tick while Degraded
            assert last_bridge_state(read_log(d)) == "Degraded"
            assert exchange(t, b"tunnel-ping-2") == b"tunnel-ping-2"
            ev.note("sustained tunnel survived a probe tick in Degraded")
            taker.close()
            wait_state(d, p, "Running")
            assert exchange(t, b"tunnel-ping-3") == b"tunnel-ping-3"
            ev.note("recovery to Running kept the same healthy tunnel socket")
            click_menu(p.pid, ids["stop"])
            wait_state(d, p, "Stopped")
            assert not port_open(("127.0.0.1", healthy))
            assert tunnel_dropped(t)
            assert p.poll() is None
            ev.note("Stop closed listeners and dropped the tunnel; process alive")
            click_menu(p.pid, ids["start"])
            wait_state(d, p, "Running")
            assert port_open(("127.0.0.1", healthy))
            t2 = connect_tunnel(("127.0.0.1", healthy), "tunnel.invalid:443")
            socks.append(t2)
            assert exchange(t2, b"tunnel-ping-4") == b"tunnel-ping-4"
            ev.note("Start re-bound listeners and served a fresh tunnel")
            click_menu(p.pid, ids["exit"])
            assert p.wait(timeout=30) == 0
            assert "Exit requested; releasing the tray guard" in read_log(d)
            ev.note("Exit released the guard and exited 0")
        finally:
            for s in socks:
                s.close()
            if p.poll() is None:
                p.kill()
                p.wait()
            taker.close()


def scenario_settings(args, ev: Evidence) -> None:
    d = Path(args.dir)
    verify_exe(d / "bridge-tray.exe", args.exe_sha256)
    cwd = d.parent / (d.name + "-cwd")
    cwd.mkdir(exist_ok=True)
    with RecordingHttpTarget(b"portable-settings-ok") as origin, \
            EchoTarget() as echo, \
            FakeUpstream(origin.address,
                         routes={"settings.invalid": echo.address}) as up:
        p0 = reserve_port()
        write_config(d, [f"127.0.0.1:{p0}"], f"127.0.0.1:{up.address[1]}")
        ids = menu_ids(1)
        p = launch(d / "bridge-tray.exe", cwd)
        socks: list[socket.socket] = []
        try:
            wait_state(d, p, "Running")
            cfg0 = (d / "config.json").read_bytes()
            click_menu(p.pid, ids["settings"])
            dlg = wait_for("Settings dialog", lambda: settings_dialog(p.pid), 30)
            assert control_text(dlg, LISTENERS_ID) == f"127.0.0.1:{p0}"
            assert control_text(dlg, UPSTREAM_ID) == f"127.0.0.1:{up.address[1]}"
            ev.note("Settings dialog shows current Listeners and Upstream")

            # True no-op: Apply with an unchanged Config must not confirm,
            # restart or rewrite anything (session.go commit returns nil on
            # equal). The dialog just closes and the Tunnel is untouched.
            post_click(dlg, APPLY_ID)
            wait_for("no-op Apply closes dialog",
                     lambda: not u32().IsWindow(dlg), 30)
            assert not message_boxes(p.pid), "no-op Apply must not ask to confirm"
            assert (d / "config.json").read_bytes() == cfg0
            assert port_open(("127.0.0.1", p0))
            ev.note("Apply with unchanged Config is a no-op (no confirm/restart)")
            click_menu(p.pid, ids["settings"])
            dlg = wait_for("Settings reopen after no-op",
                           lambda: settings_dialog(p.pid), 30)

            def error_box():
                return next(iter(message_boxes(p.pid)), None)

            def confirm_box():
                return next((h for h in message_boxes(p.pid)
                             if "Apply anyway" in (control_text(h, STATIC_ID)
                                                   or "")), None)

            # Invalid edit: visible error, no mutation.
            set_control_text(dlg, LISTENERS_ID, "not-an-address")
            post_click(dlg, APPLY_ID)
            box = wait_for("validation error box", error_box, 30)
            assert "is not host:port" in (control_text(box, STATIC_ID) or "")
            assert (d / "config.json").read_bytes() == cfg0
            assert port_open(("127.0.0.1", p0))
            post_close(box)
            wait_for("error box closed", lambda: not u32().IsWindow(box), 15)
            ev.note("invalid Listeners rejected visibly; Config and Tunnel kept")

            # Duplicate Listener: visible error, no mutation.
            set_control_text(dlg, LISTENERS_ID,
                             f"127.0.0.1:{p0}\r\n127.0.0.1:{p0}")
            post_click(dlg, APPLY_ID)
            box = wait_for("duplicate error box", error_box, 30)
            assert "duplicate Listener" in (control_text(box, STATIC_ID) or "")
            assert (d / "config.json").read_bytes() == cfg0
            post_close(box)
            wait_for("error box closed", lambda: not u32().IsWindow(box), 15)
            ev.note("duplicate Listener rejected; Config unchanged")

            # Cancel discards the draft.
            p1 = reserve_port()
            set_control_text(dlg, LISTENERS_ID, f"127.0.0.1:{p1}")
            post_click(dlg, CANCEL_ID)
            wait_for("dialog closed on cancel", lambda: not u32().IsWindow(dlg), 15)
            assert (d / "config.json").read_bytes() == cfg0
            assert port_open(("127.0.0.1", p0))
            assert not port_open(("127.0.0.1", p1))
            ev.note("Cancel discarded the draft; original Listener still serving")

            # Disruptive Apply, answered No: everything preserved.
            t = connect_tunnel(("127.0.0.1", p0), "settings.invalid:443")
            socks.append(t)
            assert exchange(t, b"settings-before") == b"settings-before"
            click_menu(p.pid, ids["settings"])
            dlg = wait_for("Settings reopen", lambda: settings_dialog(p.pid), 30)
            set_control_text(dlg, LISTENERS_ID, f"127.0.0.1:{p1}")
            post_click(dlg, APPLY_ID)
            box = wait_for("restart confirmation", confirm_box, 30)
            post_click(box, NO_ID)
            wait_for("confirmation closed", lambda: not u32().IsWindow(box), 15)
            assert u32().IsWindow(dlg)
            assert (d / "config.json").read_bytes() == cfg0
            assert exchange(t, b"settings-after-no") == b"settings-after-no"
            assert port_open(("127.0.0.1", p0))
            ev.note("Apply answered No: Config, Tunnel and Listener preserved")

            # Disruptive Apply, answered Yes: persist then rebind.
            post_click(dlg, APPLY_ID)
            box = wait_for("restart confirmation again", confirm_box, 30)
            post_click(box, YES_ID)
            wait_for("dialog closed on apply", lambda: not u32().IsWindow(dlg), 30)
            wait_for("Config persisted",
                     lambda: f"127.0.0.1:{p1}" in config_listeners(d), 30)
            wait_for("new listener serving",
                     lambda: port_open(("127.0.0.1", p1)), 30)
            assert not port_open(("127.0.0.1", p0))
            assert tunnel_dropped(t)
            assert b"portable-settings-ok" in http_get(("127.0.0.1", p1),
                                                       "fixture.invalid")
            t2 = connect_tunnel(("127.0.0.1", p1), "settings.invalid:443")
            socks.append(t2)
            assert exchange(t2, b"settings-new") == b"settings-new"
            ev.note("Apply answered Yes persisted Config, rebound Listener, "
                    "dropped the old Tunnel")

            # Apply while Stopped: save without binding or confirmation.
            click_menu(p.pid, ids["stop"])
            wait_state(d, p, "Stopped")
            assert not port_open(("127.0.0.1", p1))
            click_menu(p.pid, ids["settings"])
            dlg = wait_for("Settings while stopped",
                           lambda: settings_dialog(p.pid), 30)
            p2 = reserve_port()
            set_control_text(dlg, LISTENERS_ID, f"127.0.0.1:{p2}")
            post_click(dlg, APPLY_ID)
            wait_for("dialog closed (stopped apply)",
                     lambda: not u32().IsWindow(dlg), 30)
            assert not message_boxes(p.pid)
            wait_for("Config saved while stopped",
                     lambda: f"127.0.0.1:{p2}" in config_listeners(d), 30)
            assert not port_open(("127.0.0.1", p2))
            assert p.poll() is None
            ev.note("Apply while Stopped saved Config without binding/confirmation")

            # Start uses the saved Config.
            click_menu(p.pid, ids["start"])
            wait_state(d, p, "Running")
            assert port_open(("127.0.0.1", p2))
            assert b"portable-settings-ok" in http_get(("127.0.0.1", p2),
                                                       "fixture.invalid")
            ev.note("Start after stopped-Apply serves the saved Listener")
            click_menu(p.pid, ids["exit"])
            assert p.wait(timeout=30) == 0
            ev.note("Exit exited 0")
        finally:
            for s in socks:
                s.close()
            if p.poll() is None:
                p.kill()
                p.wait()


def scenario_guard(args, ev: Evidence) -> None:
    da, db = Path(args.dir_a), Path(args.dir_b)
    verify_exe(da / "bridge-tray.exe", args.exe_sha256)
    verify_exe(db / "bridge-tray.exe", args.exe_sha256)
    cwd = da.parent / "bridge-guard-cwd"
    cwd.mkdir(exist_ok=True)
    with RecordingHttpTarget(b"portable-guard-ok") as origin, \
            FakeUpstream(origin.address) as up:
        p0 = reserve_port()
        write_config(da, [f"127.0.0.1:{p0}"], f"127.0.0.1:{up.address[1]}")
        ids = menu_ids(1)
        a = launch(da / "bridge-tray.exe", cwd)
        try:
            wait_state(da, a, "Running")
            cfg_before = (da / "config.json").read_bytes()
            assert port_open(("127.0.0.1", p0))
            # Second Go instance, different folder, same session mutex.
            b = launch(db / "bridge-tray.exe", cwd)
            try:
                box = None
                deadline = time.monotonic() + 30
                while time.monotonic() < deadline:
                    if b.poll() is not None:
                        break
                    boxes = windows_of_class(b.pid, "#32770")
                    if boxes:
                        box = boxes[0]
                        break
                    time.sleep(0.25)
                if box is not None:
                    assert "Another Bridge instance" in (
                        control_text(box, STATIC_ID) or "")
                    post_close(box)
                    assert b.wait(timeout=15) == 1
                    ev.note("duplicate Go instance showed the blocking "
                            "explanation and exited 1")
                elif b.poll() is None:
                    b.kill()
                    b.wait()
                    ev.skip("duplicate guard: the MessageBox was not "
                            "observable on this runner, so the duplicate was "
                            "killed and the blocking exit unverified "
                            "(message text pinned by hermetic tests)")
                else:
                    assert b.returncode == 1, b.returncode
                    ev.skip("duplicate guard: the duplicate exited 1 but its "
                            "MessageBox was not observable on this runner "
                            "(message text pinned by hermetic tests)")
            finally:
                if b.poll() is None:
                    b.kill()
                    b.wait()
            assert not (db / "config.json").exists()
            assert not (db / "bridge.log").exists()
            assert a.poll() is None
            assert (da / "config.json").read_bytes() == cfg_before
            assert port_open(("127.0.0.1", p0))
            assert b"portable-guard-ok" in http_get(("127.0.0.1", p0),
                                                    "fixture.invalid")
            ev.note("incumbent untouched (Config bytes, Listener, forwarding); "
                    "second instance created no state")
            # Exit releases the guard; a fresh instance can acquire it.
            click_menu(a.pid, ids["exit"])
            assert a.wait(timeout=30) == 0
            ev.note("incumbent Exit released the session guard")
            write_config(db, [f"127.0.0.1:{p0}"], f"127.0.0.1:{up.address[1]}")
            c = launch(db / "bridge-tray.exe", cwd)
            try:
                wait_state(db, c, "Running")
                assert port_open(("127.0.0.1", p0))
                ev.note("after Exit a new instance acquired the guard and serves")
                click_menu(c.pid, ids["exit"])
                assert c.wait(timeout=30) == 0
            finally:
                if c.poll() is None:
                    c.kill()
                    c.wait()
        finally:
            if a.poll() is None:
                a.kill()
                a.wait()


def require_hosted() -> str:
    """The private mutex name, or refuse to drive a real tray here.

    The scenarios launch the extracted EXE, bind loopback Listeners and write
    portable state. Without a hosted runner and its own BRIDGE_MUTEX_NAME the
    launches contend for the default Local\\SocksHttpBridgeTray guard with
    whatever live tray the machine already runs. verify/public start no
    process and are exempt.
    """
    if os.environ.get("CI", "").strip().lower() != "true":
        raise RuntimeError(
            "packaged scenarios run only on a hosted CI runner (CI=true); "
            "verify and public are the local-safe subcommands")
    name = os.environ.get("BRIDGE_MUTEX_NAME", "").strip()
    if not name:
        raise RuntimeError(
            "packaged scenarios need BRIDGE_MUTEX_NAME (the job sets a per-run "
            "private name) so the candidate never contends for the default "
            "tray guard")
    return name


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description="Packaged-exe CI driver (#78).")
    sub = ap.add_subparsers(dest="scenario", required=True)
    for name in ("tunnel", "settings"):
        s = sub.add_parser(name)
        s.add_argument("--dir", required=True)
        s.add_argument("--exe-sha256", required=True)
        s.add_argument("--evidence", required=True)
    g = sub.add_parser("guard")
    g.add_argument("--dir-a", required=True)
    g.add_argument("--dir-b", required=True)
    g.add_argument("--exe-sha256", required=True)
    g.add_argument("--evidence", required=True)
    v = sub.add_parser("verify")
    v.add_argument("--zip", required=True)
    v.add_argument("--sidecar", required=True)
    # Written only after the sidecar matches, so a published digest is always
    # one the gate verified.
    v.add_argument("--digest-out")
    p = sub.add_parser("public")
    p.add_argument("--out", required=True)
    p.add_argument("--evidence-dir", required=True)
    p.add_argument("--revision", default=None)
    p.add_argument("--zip-name", default=None)
    p.add_argument("--zip-sha256", default=None)
    p.add_argument("--exe-sha256", default=None)
    # The whole Windows job, not just the three scenarios: a failed checksum,
    # launch, move, update or contention step must reach the report.
    p.add_argument("--job-status", default=None)
    args = ap.parse_args(argv)
    if args.scenario == "verify":
        try:
            digest = verify_zip(Path(args.zip), Path(args.sidecar))
        except ChecksumError as exc:
            print(f"FAIL: {exc}", flush=True)
            return 1
        if args.digest_out:
            Path(args.digest_out).write_text(digest + "\n", encoding="ascii",
                                             newline="\n")
        print(f"PASS: candidate checksum verified sha256={digest}", flush=True)
        return 0
    if args.scenario == "public":
        selected, overall = stage_public_evidence(
            Path(args.out), args.revision, args.zip_name, args.zip_sha256,
            args.exe_sha256, Path(args.evidence_dir), args.job_status)
        print("public evidence staged (allowlist): " + ", ".join(selected),
              flush=True)
        print(f"overall: {overall}", flush=True)
        return 0 if overall == "PASS" else 1
    try:
        require_hosted()
    except RuntimeError as exc:
        print(f"FAIL: {exc}", flush=True)
        return 2
    ev = Evidence(args.evidence)
    fn = {"tunnel": scenario_tunnel, "settings": scenario_settings,
          "guard": scenario_guard}[args.scenario]
    try:
        fn(args, ev)
        ev.note(completion_note(args.scenario))
        return 0
    except Exception as exc:
        ev.fail(f"scenario {args.scenario} failed: {exc}")
        raise


if __name__ == "__main__":
    sys.exit(main())
