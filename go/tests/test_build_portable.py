"""Tests for go/scripts/build_portable.py (issue #77, spec #71).

Housed under /go (excluded from the Python sdist, ADR-0005): the builder
serves only the Go candidate. Collected by a normal `pytest` run via
testpaths. Headless: the subprocess seam is fake -- git answers from the
rig and a fake go build writes known exe bytes. ZIP assembly, naming, the
SHA-256 sidecar and the exact-revision guard run for real in pytest tmp
dirs. No real toolchain build, repo tag, push or GitHub state is touched;
the real candidate build is a maintainer/CI step, not a unit test.
"""

import hashlib
import importlib.util
import json
import subprocess
import zipfile
from pathlib import Path
from types import SimpleNamespace

import pytest

REPO_ROOT = Path(__file__).resolve().parents[2]
_spec = importlib.util.spec_from_file_location(
    "build_portable", REPO_ROOT / "go" / "scripts" / "build_portable.py")
assert _spec is not None and _spec.loader is not None
bp = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bp)

FAKE_SHA = "1234567890abcdef1234567890abcdef12345678"
OTHER_SHA = "ffffffffffffffffffffffffffffffffffffffff"
EXE_BYTES = b"FAKE-PORTABLE-EXE\x00not a real PE"
ZIP_NAME = "socks-http-bridge-portable-9.9.9-windows-x64.zip"
MEMBERS = {"bridge-tray.exe", "README.txt", "config.example.json",
           "BUILD-INFO.txt"}


@pytest.fixture
def rig(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> SimpleNamespace:
    """A fake checkout: pyproject 9.9.9, the real shipped portable docs,
    fake git answers and a fake go build. out_dir stays empty until a
    build succeeds."""
    repo = tmp_path / "repo"
    (repo / "go" / "portable").mkdir(parents=True)
    (repo / "pyproject.toml").write_text(
        '[project]\nname = "socks-http-bridge"\nversion = "9.9.9"\n',
        encoding="utf-8")
    for name in ("README.txt", "config.example.json"):
        # Fixture prep: LF content regardless of this checkout's autocrlf.
        (repo / "go" / "portable" / name).write_bytes(
            (REPO_ROOT / "go" / "portable" / name).read_bytes()
            .replace(b"\r\n", b"\n"))
    out = tmp_path / "out"
    out.mkdir()
    r = SimpleNamespace(repo=repo, out=out, head=FAKE_SHA, status="",
                        untracked="", show_untracked="all",
                        head_rc=0, status_rc=0,
                        events=[], go=str(tmp_path / "go.exe"))

    def fake_run(cmd: list[str], *, cwd: Path | None = None,
                 env: dict[str, str] | None = None
                 ) -> subprocess.CompletedProcess[str]:
        r.events.append((tuple(cmd), cwd, env))
        if cmd[0] == "git":
            if cmd[1:3] == ["rev-parse", "--verify"]:
                rev = cmd[3].removesuffix("^{commit}")
                if rev in ("HEAD", "v9.9.9"):
                    return subprocess.CompletedProcess(cmd, 0, FAKE_SHA + "\n")
                return subprocess.CompletedProcess(cmd, 128, "", "unknown rev")
            if cmd[1:] == ["rev-parse", "HEAD"]:
                if r.head_rc:
                    return subprocess.CompletedProcess(
                        cmd, r.head_rc, "", "fatal: not a git repository")
                return subprocess.CompletedProcess(cmd, 0, r.head + "\n")
            if cmd[1:3] == ["status", "--porcelain"]:
                if r.status_rc:
                    return subprocess.CompletedProcess(
                        cmd, r.status_rc, "", "fatal: git status exploded")
                # Simulate user config status.showUntrackedFiles=no: without
                # an explicit --untracked-files=all, untracked inputs vanish.
                if ("--untracked-files=all" in cmd
                        or r.show_untracked != "no"):
                    return subprocess.CompletedProcess(
                        cmd, 0, r.status + r.untracked)
                return subprocess.CompletedProcess(cmd, 0, r.status)
            raise AssertionError(f"unexpected git command: {cmd}")
        if cmd[0] == r.go and cmd[1] == "build":
            dest = Path(cmd[cmd.index("-o") + 1])
            dest.write_bytes(EXE_BYTES)
            return subprocess.CompletedProcess(cmd, 0)
        raise AssertionError(f"unexpected command: {cmd}")

    monkeypatch.setattr(bp, "run", fake_run)
    monkeypatch.setattr(bp, "find_go", lambda: r.go)
    return r


def _go_event(r: SimpleNamespace) -> tuple[tuple[str, ...], Path | None,
                                          dict[str, str] | None]:
    return next(e for e in r.events if e[0][0] == r.go)


def test_zip_members_are_exe_instructions_example_config_build_info(
        rig: SimpleNamespace) -> None:
    zip_path = bp.build(rig.repo, rig.out)
    assert zip_path == rig.out / ZIP_NAME
    with zipfile.ZipFile(zip_path) as zf:
        assert set(zf.namelist()) == MEMBERS  # no config.json, no log
        assert zf.read("bridge-tray.exe") == EXE_BYTES
        assert zf.read("README.txt") == (
            rig.repo / "go" / "portable" / "README.txt").read_bytes()


def test_name_and_build_info_identify_version_revision_target(
        rig: SimpleNamespace) -> None:
    zip_path = bp.build(rig.repo, rig.out)
    assert zip_path.name == ZIP_NAME
    with zipfile.ZipFile(zip_path) as zf:
        info = zf.read("BUILD-INFO.txt").decode("utf-8")
    assert "version: 9.9.9" in info
    assert f"revision: {FAKE_SHA}" in info
    assert "target: windows-x64" in info


def test_sha256_sidecar_matches_the_written_archive(
        rig: SimpleNamespace) -> None:
    zip_path = bp.build(rig.repo, rig.out)
    sidecar = rig.out / (ZIP_NAME + ".sha256")
    digest = hashlib.sha256(zip_path.read_bytes()).hexdigest()
    # Byte-exact sha256sum format: LF only, two spaces, trailing newline.
    # CRLF breaks `sha256sum -c` (the filename gains a stray \r).
    assert sidecar.read_bytes() == f"{digest}  {ZIP_NAME}\n".encode()
    parsed_digest, name = sidecar.read_text(encoding="utf-8").split()
    assert name == ZIP_NAME
    assert parsed_digest == digest


def test_go_build_is_console_free_windows_x64_from_go_module(
        rig: SimpleNamespace) -> None:
    bp.build(rig.repo, rig.out)
    cmd, cwd, env = _go_event(rig)
    assert cmd[1] == "build"
    assert "-trimpath" in cmd
    # The packaged About version is linker-injected from pyproject.toml;
    # no runtime sidecar is trusted.
    assert cmd[cmd.index("-ldflags") + 1] == (
        "-H windowsgui -X github.com/krasotinpa/socks-http-bridge/"
        "go/internal/trayapp.version=9.9.9")
    assert cmd[-1] == "./cmd/bridge-tray"
    assert cwd == rig.repo / "go"
    assert env is not None
    assert env["GOOS"] == "windows"
    assert env["GOARCH"] == "amd64"
    assert env["CGO_ENABLED"] == "0"


def test_exe_version_follows_pyproject_not_a_constant(
        rig: SimpleNamespace) -> None:
    (rig.repo / "pyproject.toml").write_text(
        '[project]\nname = "socks-http-bridge"\nversion = "7.7.7"\n',
        encoding="utf-8")
    bp.build(rig.repo, rig.out)
    cmd, _cwd, _env = _go_event(rig)
    assert "trayapp.version=7.7.7" in cmd[cmd.index("-ldflags") + 1]


def test_dirty_tree_refuses_to_build(rig: SimpleNamespace) -> None:
    rig.status = " M go/internal/config/config.go\n"
    with pytest.raises(bp.BuildError, match="dirty"):
        bp.build(rig.repo, rig.out)
    assert list(rig.out.iterdir()) == []


def test_revision_mismatch_refuses_to_build(rig: SimpleNamespace) -> None:
    rig.head = OTHER_SHA
    with pytest.raises(bp.BuildError, match="checkout"):
        bp.build(rig.repo, rig.out, revision="v9.9.9")
    assert list(rig.out.iterdir()) == []


def test_unknown_revision_refuses_to_build(rig: SimpleNamespace) -> None:
    with pytest.raises(bp.BuildError, match="no-such-rev"):
        bp.build(rig.repo, rig.out, revision="no-such-rev")
    assert list(rig.out.iterdir()) == []


def test_head_rev_parse_error_is_not_a_clean_checkout(
        rig: SimpleNamespace) -> None:
    # Fail closed: a failed git command with empty stdout must never be
    # mistaken for a usable checkout; no candidate may be produced.
    rig.head_rc = 128
    with pytest.raises(bp.BuildError, match="rev-parse HEAD failed"):
        bp.build(rig.repo, rig.out)
    assert list(rig.out.iterdir()) == []


def test_status_error_is_not_a_clean_checkout(rig: SimpleNamespace) -> None:
    rig.status_rc = 128
    with pytest.raises(bp.BuildError, match="git status failed"):
        bp.build(rig.repo, rig.out)
    assert list(rig.out.iterdir()) == []


def test_untracked_inputs_detected_even_when_user_config_hides_them(
        rig: SimpleNamespace) -> None:
    # status.showUntrackedFiles=no must not blind the cleanliness gate to
    # untracked build inputs; the builder pins --untracked-files=all.
    rig.show_untracked = "no"
    rig.untracked = "?? go/portable/stray-input.txt\n"
    with pytest.raises(bp.BuildError, match="dirty"):
        bp.build(rig.repo, rig.out)
    assert list(rig.out.iterdir()) == []


def test_all_members_including_exe_are_deflated(
        rig: SimpleNamespace) -> None:
    # ZipInfo defaults to ZIP_STORED and overrides the ZipFile compression;
    # every actual member must be written ZIP_DEFLATED.
    zip_path = bp.build(rig.repo, rig.out)
    with zipfile.ZipFile(zip_path) as zf:
        for name in MEMBERS:
            assert zf.getinfo(name).compress_type == zipfile.ZIP_DEFLATED, name


def test_local_tag_fixture_builds_and_never_tags_pushes_or_publishes(
        rig: SimpleNamespace) -> None:
    zip_path = bp.build(rig.repo, rig.out, revision="v9.9.9")
    with zipfile.ZipFile(zip_path) as zf:
        assert f"revision: {FAKE_SHA}" in zf.read("BUILD-INFO.txt").decode()
    for cmd, _cwd, _env in rig.events:
        assert cmd[0] in ("git", rig.go)
        joined = " ".join(cmd[1:]).lower()  # args only: tmp paths echo the test name
        for forbidden in ("tag", "push", "gh ", "release", "upload"):
            assert forbidden not in joined


def test_text_members_are_lf_normalized_for_any_checkout(
        rig: SimpleNamespace) -> None:
    # A fresh Windows checkout (core.autocrlf=true) hands the script CRLF
    # text; with a fixed Go toolchain and build settings, the same revision
    # must still yield the same ZIP bytes.
    (rig.repo / "go" / "portable" / "README.txt").write_bytes(
        b"line one\r\nline two\r\n")
    (rig.repo / "go" / "portable" / "config.example.json").write_bytes(
        b'{\r\n  "listeners": ["127.0.0.1:8118"]\r\n}\r\n')
    zip_path = bp.build(rig.repo, rig.out)
    with zipfile.ZipFile(zip_path) as zf:
        assert zf.read("README.txt") == b"line one\nline two\n"
        assert zf.read("config.example.json") == (
            b'{\n  "listeners": ["127.0.0.1:8118"]\n}\n')


def test_example_config_is_the_spec_first_run_defaults() -> None:
    # Independent source of truth: spec #71 first-launch defaults, not
    # the script's own reading of the file.
    data = json.loads((REPO_ROOT / "go" / "portable" /
                       "config.example.json").read_text(encoding="utf-8"))
    assert data == {"listeners": ["127.0.0.1:8118"],
                    "upstream": "127.0.0.1:9090"}


def test_readme_documents_lifecycle_and_user_managed_protection() -> None:
    text = (REPO_ROOT / "go" / "portable" / "README.txt").read_text(
        encoding="utf-8").lower()
    for topic in ("extract", "double-click", "exit", "update", "rollback",
                  "endpoint protection", "get-filehash", "config.json",
                  "bridge.log", "open log", "about", "hover"):
        assert topic in text, f"README.txt does not document {topic!r}"
