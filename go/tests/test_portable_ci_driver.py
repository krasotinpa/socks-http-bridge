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
    # Stop, Settings, Exit IP Test, Open Log, About, Exit — systray assigns
    # sequential creation-order IDs.
    assert drv.menu_ids(1) == {"start": 5, "stop": 6, "settings": 7,
                               "exit_ip": 8, "open_log": 9, "about": 10,
                               "exit": 11}
    assert drv.menu_ids(2) == {"start": 6, "stop": 7, "settings": 8,
                               "exit_ip": 9, "open_log": 10, "about": 11,
                               "exit": 12}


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
    (ev / "tunnel.txt").write_text(
        "PASS: scenario tunnel complete\n", encoding="utf-8")
    (ev / "settings.txt").write_text("FAIL: settings broke\n", encoding="utf-8")
    # guard.txt absent -> MISSING; the report must still be produced.
    out = tmp_path / "public"
    digest = "a" * 64
    selected, overall = drv.stage_public_evidence(
        out, "rev123", "cand.zip", digest, "b" * 64, ev, "success")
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
    assert overall == "FAIL"


# --- Fail-closed public report (review blocker B1) ---

def _evidence(tmp_path: Path, **files: str) -> Path:
    """An evidence directory with the given '<scenario> = text' files."""
    ev = tmp_path / "evidence"
    ev.mkdir(exist_ok=True)
    for scenario, text in files.items():
        (ev / f"{scenario}.txt").write_text(text, encoding="utf-8")
    return ev


def _all_complete(tmp_path: Path) -> Path:
    return _evidence(tmp_path, **{
        s: f"PASS: scenario {s} complete\n"
        for s in ("tunnel", "settings", "guard")})


def test_scenario_outcome_needs_the_exact_completion_line():
    # A log that stops after its PASS notes is truncated, not a pass - the
    # old rule (no "FAIL:" -> PASS) called exactly that a pass.
    truncated = "PASS: partial bind: one serving\n"
    assert drv.scenario_outcome("tunnel", truncated) == "INCOMPLETE"
    assert drv.scenario_outcome(
        "tunnel", truncated + "PASS: scenario tunnel complete\n") == "PASS"


def test_scenario_outcome_needs_its_own_completion_line():
    assert drv.scenario_outcome(
        "settings", "PASS: scenario tunnel complete\n") == "INCOMPLETE"


def test_scenario_outcome_missing_and_failed():
    assert drv.scenario_outcome("guard", None) == "MISSING"
    assert drv.scenario_outcome("guard", "") == "INCOMPLETE"
    assert drv.scenario_outcome(
        "settings",
        "PASS: x\nFAIL: Apply broke\nPASS: scenario settings complete\n"
    ) == "FAIL"


def test_scenario_outcome_skip_is_never_pass():
    # The guard dialog is not always observable on a hosted runner; a SKIP
    # line must not be reported as PASS.
    text = ("PASS: incumbent untouched\n"
            "SKIP: duplicate MessageBox not observable on this runner\n"
            "PASS: scenario guard complete\n")
    assert drv.scenario_outcome("guard", text) == "SKIP"


def test_evidence_skip_line_is_explicit(tmp_path):
    ev = drv.Evidence(str(tmp_path / "g.txt"))
    ev.skip("dialog not observable")
    assert (tmp_path / "g.txt").read_text(encoding="ascii") == (
        "SKIP: dialog not observable\n")


def test_overall_pass_needs_every_scenario_and_a_successful_job(tmp_path):
    ev = _all_complete(tmp_path)
    out = tmp_path / "public"
    _, overall = drv.stage_public_evidence(
        out, "rev", "cand.zip", "a" * 64, "b" * 64, ev, "success")
    assert overall == "PASS"
    report = (out / "test-report.txt").read_text(encoding="ascii")
    assert "overall: PASS" in report
    assert "coverage: 3/3 scenarios fully passed (skipped 0, failed 0, " \
           "incomplete 0, missing 0)" in report


def test_overall_fails_when_an_earlier_job_step_failed(tmp_path):
    # All three driver scenarios can pass while a checksum/launch/move/
    # update/contention step failed the job: the gate must not read PASS.
    ev = _all_complete(tmp_path)
    out = tmp_path / "public"
    _, overall = drv.stage_public_evidence(
        out, "rev", "cand.zip", "a" * 64, "b" * 64, ev, "failure")
    assert overall.startswith("FAIL")
    report = (out / "test-report.txt").read_text(encoding="ascii")
    assert "windows job status: failure" in report
    assert "overall: PASS" not in report


def test_overall_is_unverified_without_a_job_status(tmp_path):
    ev = _all_complete(tmp_path)
    _, overall = drv.stage_public_evidence(
        tmp_path / "public", "rev", "cand.zip", "a" * 64, "b" * 64, ev, None)
    assert overall.startswith("UNVERIFIED")


def test_overall_is_incomplete_when_a_scenario_skipped(tmp_path):
    ev = _evidence(tmp_path,
                   tunnel="PASS: scenario tunnel complete\n",
                   settings="PASS: scenario settings complete\n",
                   guard="SKIP: dialog not observable\n"
                         "PASS: scenario guard complete\n")
    out = tmp_path / "public"
    _, overall = drv.stage_public_evidence(
        out, "rev", "cand.zip", "a" * 64, "b" * 64, ev, "success")
    assert overall.startswith("INCOMPLETE")
    report = (out / "test-report.txt").read_text(encoding="ascii")
    assert "guard: SKIP" in report
    assert "skipped 1" in report
    assert "overall: PASS" not in report


def test_stage_publishes_the_report_only_without_a_verified_digest(tmp_path):
    # Early failure (no candidate built or verified): a report-only artifact.
    ev = _evidence(tmp_path, tunnel="FAIL: no candidate\n")
    out = tmp_path / "public"
    selected, overall = drv.stage_public_evidence(
        out, None, None, None, None, ev, "failure")
    assert selected == ["test-report.txt"]
    assert sorted(p.name for p in out.iterdir()) == ["test-report.txt"]
    report = (out / "test-report.txt").read_text(encoding="ascii")
    assert "revision: UNAVAILABLE" in report
    assert "candidate zip sha256: UNAVAILABLE" in report
    assert "overall: PASS" not in report
    assert overall != "PASS"


def test_stage_never_publishes_a_non_sha256_digest(tmp_path):
    # An unmatched/partial digest must not look verified.
    ev = _all_complete(tmp_path)
    for bad in ("", "not-a-digest", "a" * 40, "a" * 64 + "\nmore"):
        out = tmp_path / "public"
        selected, _ = drv.stage_public_evidence(
            out, "rev", "cand.zip", bad, "b" * 64, ev, "success")
        assert selected == ["test-report.txt"], bad
        assert not (out / "candidate-sha256.txt").exists()


def test_stage_clears_a_stale_digest_from_an_earlier_run(tmp_path):
    ev = _all_complete(tmp_path)
    out = tmp_path / "public"
    out.mkdir()
    (out / "candidate-sha256.txt").write_text(f"{'f' * 64}  old.zip\n",
                                              encoding="ascii")
    (out / "BUILD-INFO.txt").write_text("revision: old\n", encoding="ascii")
    drv.stage_public_evidence(out, "rev", "cand.zip", None, None, ev, "success")
    # A previous run's digest (and any stray raw evidence) must not survive
    # into the uploaded artifact.
    assert sorted(p.name for p in out.iterdir()) == ["test-report.txt"]


def test_verify_cli_writes_the_digest_only_after_a_match(tmp_path):
    zip_path, sidecar, digest = _candidate(tmp_path)
    got = tmp_path / "verified-sha256.txt"
    assert drv.main(["verify", f"--zip={zip_path}", f"--sidecar={sidecar}",
                     f"--digest-out={got}"]) == 0
    assert got.read_text(encoding="ascii") == f"{digest}\n"
    # Unmatched archive: no digest file may appear for the failed gate.
    data = bytearray(zip_path.read_bytes())
    data[-1] ^= 0xFF
    zip_path.write_bytes(bytes(data))
    gone = tmp_path / "again.txt"
    assert drv.main(["verify", f"--zip={zip_path}", f"--sidecar={sidecar}",
                     f"--digest-out={gone}"]) == 1
    assert not gone.exists()


def test_public_cli_fails_closed_unless_the_report_is_pass(tmp_path):
    ev = _all_complete(tmp_path)
    out = tmp_path / "public"
    digest = "a" * 64
    base = [f"--out={out}", f"--evidence-dir={ev}", "--revision=rev",
            "--zip-name=cand.zip", f"--zip-sha256={digest}",
            f"--exe-sha256={'b' * 64}"]
    assert drv.main(["public", *base, "--job-status=success"]) == 0
    assert drv.main(["public", *base, "--job-status=failure"]) == 1
    assert "overall: PASS" not in (out / "test-report.txt").read_text(
        encoding="ascii")


def test_public_files_are_lf_only(tmp_path):
    # candidate-sha256.txt must stay sha256sum format even on Windows
    # (write_text would otherwise emit CRLF and break sha256sum -c).
    ev = _all_complete(tmp_path)
    out = tmp_path / "public"
    drv.stage_public_evidence(out, "rev", "cand.zip", "a" * 64, "b" * 64, ev,
                              "success")
    for name in ("candidate-sha256.txt", "test-report.txt"):
        assert b"\r" not in (out / name).read_bytes(), name


# --- Hosted-only guard for the packaged scenarios (review blocker B2) ---

def test_packaged_scenario_refuses_outside_ci(tmp_path, monkeypatch):
    monkeypatch.delenv("CI", raising=False)
    monkeypatch.delenv("BRIDGE_MUTEX_NAME", raising=False)
    evidence = tmp_path / "tunnel.txt"
    rc = drv.main(["tunnel", f"--dir={tmp_path}", f"--exe-sha256={'a' * 64}",
                   f"--evidence={evidence}"])
    assert rc == 2
    # Refusing must not leave an evidence file a report could read as PASS.
    assert not evidence.exists()


def test_packaged_scenario_needs_the_private_mutex_name(tmp_path, monkeypatch):
    monkeypatch.setenv("CI", "true")
    monkeypatch.delenv("BRIDGE_MUTEX_NAME", raising=False)
    evidence = tmp_path / "guard.txt"
    rc = drv.main(["guard", f"--dir-a={tmp_path}", f"--dir-b={tmp_path}",
                   f"--exe-sha256={'a' * 64}", f"--evidence={evidence}"])
    assert rc == 2
    assert not evidence.exists()


def test_require_hosted_returns_the_private_mutex_name(monkeypatch):
    monkeypatch.setenv("CI", "true")
    monkeypatch.setenv("BRIDGE_MUTEX_NAME", "Local\\SocksHttpBridge-CI-1-1")
    assert drv.require_hosted() == "Local\\SocksHttpBridge-CI-1-1"
