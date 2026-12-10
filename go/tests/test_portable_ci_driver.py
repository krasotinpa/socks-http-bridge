"""Headless tests for go/testdata/portable_ci_driver.py (issue #78).

Only the pure helpers run here: the Win32 driving and the packaged-exe
scenarios are hosted-Windows-CI-only (no desktop automation locally).
Import pattern mirrors test_build_portable.py.
"""

import hashlib
import importlib.util
import socket
import struct
import zipfile
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parents[2]
_spec = importlib.util.spec_from_file_location(
    "portable_ci_driver",
    REPO_ROOT / "go" / "testdata" / "portable_ci_driver.py")
assert _spec is not None and _spec.loader is not None
drv = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(drv)


def test_menu_ids_match_main_go_creation_order():
    # Worked example from main.go: state item (1), one disabled row per
    # initial diagnostic (listeners + upstream), separator, then Start,
    # Stop, Settings, Exit — systray assigns sequential creation-order IDs.
    assert drv.menu_ids(1) == {"start": 5, "stop": 6, "settings": 7, "exit": 8}
    assert drv.menu_ids(2) == {"start": 6, "stop": 7, "settings": 8, "exit": 9}


def test_last_bridge_state_reads_the_latest_logged_state():
    # applog format: "2006-01-02 15:04:05,mmm INFO Bridge State: X; [rows]".
    log = (
        "2026-12-10 06:00:00,123 INFO Portable tray starting; "
        "listeners=[127.0.0.1:1] upstream=127.0.0.1:2\n"
        "2026-12-10 06:00:01,456 INFO Bridge State: Degraded; "
        "[Listener 127.0.0.1:1 \u2014 failed to bind]\n"
        "2026-12-10 06:00:11,789 INFO Bridge State: Running; "
        "[Listener 127.0.0.1:1 \u2014 serving]\n")
    assert drv.last_bridge_state(log) == "Running"
    assert drv.last_bridge_state(
        "2026-12-10 06:00:00,123 INFO Bridge State: Stopped; []\n") == "Stopped"
    assert drv.last_bridge_state(
        "2026-12-10 06:00:00,123 INFO Portable tray starting; listeners=[]\n"
    ) is None
    assert drv.last_bridge_state("") is None


def test_http_request_is_absolute_form_with_close():
    # listener.go forwards ordinary HTTP only in absolute-form; the
    # unresolved hostname must reach the Upstream as the request target.
    assert drv.http_request("fixture.invalid") == (
        b"GET http://fixture.invalid/ HTTP/1.1\r\n"
        b"Host: fixture.invalid\r\n"
        b"Connection: close\r\n\r\n")


def _candidate(tmp_path: Path) -> tuple[Path, Path, str]:
    """A real (tiny) ZIP plus its correct sha256sum-format sidecar."""
    zip_path = tmp_path / "socks-http-bridge-portable-9.9.9-windows-x64.zip"
    with zipfile.ZipFile(zip_path, "w") as zf:
        zf.writestr("bridge-tray.exe", b"FAKE-PORTABLE-EXE\x00not a real PE")
        zf.writestr("BUILD-INFO.txt", "revision: 0123456789\n")
    digest = hashlib.sha256(zip_path.read_bytes()).hexdigest()
    sidecar = tmp_path / (zip_path.name + ".sha256")
    sidecar.write_text(f"{digest}  {zip_path.name}\n", encoding="utf-8")
    return zip_path, sidecar, digest


def test_verify_zip_accepts_matching_sidecar(tmp_path):
    zip_path, sidecar, digest = _candidate(tmp_path)
    assert drv.verify_zip(zip_path, sidecar) == digest


def test_verify_zip_rejects_corrupted_archive(tmp_path):
    # Deterministic negative: flip one byte of the archive; the sidecar
    # digest no longer matches, so the gate must reject before any run.
    zip_path, sidecar, _ = _candidate(tmp_path)
    data = bytearray(zip_path.read_bytes())
    data[-1] ^= 0xFF
    zip_path.write_bytes(bytes(data))
    with pytest.raises(drv.ChecksumError, match="checksum mismatch"):
        drv.verify_zip(zip_path, sidecar)


def test_verify_zip_rejects_mismatched_sidecar(tmp_path):
    # Deterministic negative: a sidecar naming the right archive but a
    # wrong digest must be rejected even though the archive is intact.
    zip_path, sidecar, _ = _candidate(tmp_path)
    sidecar.write_text(
        f"{'f' * 64}  {zip_path.name}\n", encoding="utf-8")
    with pytest.raises(drv.ChecksumError, match="checksum mismatch"):
        drv.verify_zip(zip_path, sidecar)


def test_verify_zip_rejects_wrong_archive_name(tmp_path):
    zip_path, sidecar, digest = _candidate(tmp_path)
    sidecar.write_text(f"{digest}  some-other.zip\n", encoding="utf-8")
    with pytest.raises(drv.ChecksumError, match="sidecar names"):
        drv.verify_zip(zip_path, sidecar)


def test_verify_zip_rejects_missing_sidecar(tmp_path):
    zip_path, _, _ = _candidate(tmp_path)
    with pytest.raises(drv.ChecksumError, match="cannot read sidecar"):
        drv.verify_zip(zip_path, tmp_path / "absent.sha256")


def test_tunnel_dropped_idle_socket_is_not_dropped():
    # Regression: an open but idle socket (peer sends nothing) times out on
    # recv; a timeout is NOT a drop. Only EOF / actual closure counts.
    a, b = socket.socketpair()
    try:
        assert drv.tunnel_dropped(a, timeout=0.3) is False
    finally:
        a.close()
        b.close()


def test_tunnel_dropped_eof_is_dropped():
    a, b = socket.socketpair()
    try:
        b.close()  # peer EOF -> recv returns b""
        assert drv.tunnel_dropped(a, timeout=2) is True
    finally:
        a.close()


def test_tunnel_dropped_reset_is_dropped():
    a, b = socket.socketpair()
    try:
        # SO_LINGER {on, 0} makes close() send RST: an actual closure.
        b.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
        b.close()
        assert drv.tunnel_dropped(a, timeout=2) is True
    finally:
        a.close()


def test_public_evidence_selection_excludes_zip_exe_config_log():
    # The public upload allowlist must pick ONLY the digest + report, even
    # when the surrounding evidence holds the candidate ZIP/EXE and raw state.
    names = [
        "socks-http-bridge-portable-0.1.3-windows-x64.zip",
        "socks-http-bridge-portable-0.1.3-windows-x64.zip.sha256",
        "bridge-tray.exe",
        "config.json",
        "bridge.log",
        "BUILD-INFO.txt",
        "candidate-identity.txt",
        "tunnel.txt",
        "settings.txt",
        "guard.txt",
        "candidate-sha256.txt",
        "test-report.txt",
    ]
    assert drv.select_public_evidence(names) == [
        "candidate-sha256.txt", "test-report.txt"]
    assert set(drv.PUBLIC_EVIDENCE_ALLOWLIST) == {
        "candidate-sha256.txt", "test-report.txt"}


def test_stage_public_evidence_writes_only_allowlisted_files(tmp_path):
    ev = tmp_path / "evidence"
    ev.mkdir()
    (ev / "tunnel.txt").write_text("PASS: tunnel ok\n", encoding="utf-8")
    (ev / "settings.txt").write_text("FAIL: settings broke\n", encoding="utf-8")
    # guard.txt absent -> MISSING; the report must still be produced.
    out = tmp_path / "public"
    digest = "a" * 64
    selected = drv.stage_public_evidence(
        out, "rev123", "cand.zip", digest, "b" * 64, ev)
    assert selected == ["candidate-sha256.txt", "test-report.txt"]
    # Only the two allowlisted files exist - no ZIP/EXE/Config/log leaked.
    assert sorted(p.name for p in out.iterdir()) == [
        "candidate-sha256.txt", "test-report.txt"]
    assert (out / "candidate-sha256.txt").read_text(
        encoding="ascii") == f"{digest}  cand.zip\n"
    report = (out / "test-report.txt").read_text(encoding="ascii")
    assert "revision: rev123" in report
    assert f"candidate zip sha256: {digest}" in report
    assert "tunnel: PASS" in report
    assert "settings: FAIL" in report
    assert "guard: MISSING" in report
    assert "overall: FAIL" in report
