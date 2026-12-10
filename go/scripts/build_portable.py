"""Build the portable Windows x64 release-candidate ZIP + SHA-256 (#77).

Run from the repo root:
  uv run python go/scripts/build_portable.py --out-dir DIR [--revision REV]

Builds ONLY from an exact committed revision: --revision (default HEAD)
must resolve to the checked-out commit and the tree must be clean, so
BUILD-INFO.txt inside the ZIP names the very source it was built from.
The version comes from pyproject.toml -- the single source of truth
for the builder and release tags (ADR-0006); the target is windows-x64.

ZIP members: bridge-tray.exe (self-contained, console-free), README.txt
(extract/double-click/Exit/update/rollback), config.example.json (never
the active config.json) and BUILD-INFO.txt. No active Config or log is
packaged. The <zip>.sha256 sidecar is verified against the written
archive before the build reports success.

Local-only by design: no gh, no tag creation, no push, no publication --
publishing the candidate is the maintainer gate (#79). Go discovery:
GO_BIN env var, then PATH.
"""

import argparse
import hashlib
import os
import shutil
import subprocess
import sys
import tempfile
import tomllib
import zipfile
from pathlib import Path

TARGET = "windows-x64"
# Fixed entry timestamps: with a fixed Go toolchain and build settings,
# the same revision yields the same ZIP bytes.
_ZIP_DATE = (1980, 1, 1, 0, 0, 0)


class BuildError(Exception):
    """Fatal build problem; the message is safe to show the user."""


def run(cmd: list[str], *, cwd: Path | None = None,
        env: dict[str, str] | None = None) -> subprocess.CompletedProcess[str]:
    """The subprocess-runner seam: every external command goes through
    here, console hidden. Callers check returncode themselves."""
    return subprocess.run(
        cmd, check=False, capture_output=True, text=True, encoding="utf-8",
        creationflags=subprocess.CREATE_NO_WINDOW, cwd=cwd, env=env)


def find_go() -> str:
    """GO_BIN env var -> PATH."""
    env = os.environ.get("GO_BIN")
    if env:
        return env
    found = shutil.which("go")
    if not found:
        raise BuildError("go not found on PATH; set GO_BIN to go.exe")
    return found


def _git(repo_root: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return run(["git", *args], cwd=repo_root)


def resolve_revision(repo_root: Path, revision: str) -> str:
    """The full commit SHA the candidate must be built from: --revision
    resolved, equal to the checkout, with a clean tree."""
    resolved = _git(repo_root, "rev-parse", "--verify", f"{revision}^{{commit}}")
    if resolved.returncode != 0:
        raise BuildError(f"unknown revision {revision!r}: "
                         f"{resolved.stderr.strip()}")
    sha = resolved.stdout.strip()
    # Fail closed on every provenance command: empty stdout from a FAILED
    # git call is not a clean checkout and must never yield a candidate.
    head_result = _git(repo_root, "rev-parse", "HEAD")
    if head_result.returncode != 0:
        raise BuildError(
            f"git rev-parse HEAD failed (exit {head_result.returncode}): "
            f"{head_result.stderr.strip()}")
    head = head_result.stdout.strip()
    if head != sha:
        raise BuildError(
            f"checkout is at {head}, not {revision} ({sha}); "
            "check out the exact revision before building a candidate")
    # --untracked-files=all: user config status.showUntrackedFiles=no must
    # not hide untracked build inputs from the cleanliness gate.
    status_result = _git(repo_root, "status", "--porcelain",
                         "--untracked-files=all")
    if status_result.returncode != 0:
        raise BuildError(
            f"git status failed (exit {status_result.returncode}): "
            f"{status_result.stderr.strip()}")
    status = status_result.stdout
    if status.strip():
        raise BuildError("working tree is dirty; commit or stash before "
                         f"building a candidate:\n{status.strip()}")
    return sha


def read_version(repo_root: Path) -> str:
    with (repo_root / "pyproject.toml").open("rb") as fh:
        return tomllib.load(fh)["project"]["version"]


def build_exe(go: str, repo_root: Path, dest: Path, version: str) -> None:
    env = dict(os.environ, GOOS="windows", GOARCH="amd64", CGO_ENABLED="0")
    # The About version is linker-injected from pyproject.toml so the
    # packaged binary reports its own build, never a runtime sidecar.
    ldflags = ("-H windowsgui -X github.com/krasotinpa/socks-http-bridge/"
               f"go/internal/trayapp.version={version}")
    result = run([go, "build", "-trimpath", "-ldflags", ldflags,
                  "-o", str(dest), "./cmd/bridge-tray"],
                 cwd=repo_root / "go", env=env)
    if result.returncode != 0:
        raise BuildError(f"go build failed:\n{result.stderr.strip()}")


def build(repo_root: Path, out_dir: Path, revision: str = "HEAD") -> Path:
    """Build the candidate ZIP + verified SHA-256 sidecar; return the ZIP."""
    sha = resolve_revision(repo_root, revision)
    version = read_version(repo_root)
    go = find_go()
    out_dir.mkdir(parents=True, exist_ok=True)
    zip_path = out_dir / f"socks-http-bridge-portable-{version}-{TARGET}.zip"
    build_info = (f"product: socks-http-bridge portable\n"
                  f"version: {version}\n"
                  f"revision: {sha}\n"
                  f"target: {TARGET}\n")
    with tempfile.TemporaryDirectory() as tmp:
        exe = Path(tmp) / "bridge-tray.exe"
        build_exe(go, repo_root, exe, version)
        # Text members are LF-normalized so a checkout's core.autocrlf
        # cannot change the ZIP bytes. Reproducibility (same revision ->
        # same ZIP) holds for a fixed Go toolchain and build settings.
        members = {
            "bridge-tray.exe": exe.read_bytes(),
            "README.txt": (repo_root / "go" / "portable" / "README.txt")
            .read_bytes().replace(b"\r\n", b"\n"),
            "config.example.json":
                (repo_root / "go" / "portable" / "config.example.json")
                .read_bytes().replace(b"\r\n", b"\n"),
            "BUILD-INFO.txt": build_info.encode("utf-8"),
        }
    with zipfile.ZipFile(zip_path, "w") as zf:
        for name, data in members.items():
            info = zipfile.ZipInfo(name, date_time=_ZIP_DATE)
            # ZipInfo defaults to ZIP_STORED and overrides the ZipFile's
            # compression; set it per member so the exe is deflated too.
            info.compress_type = zipfile.ZIP_DEFLATED
            zf.writestr(info, data)
    digest = hashlib.sha256(zip_path.read_bytes()).hexdigest()
    sidecar = out_dir / (zip_path.name + ".sha256")
    # LF only: sha256sum -c treats a stray \r as part of the filename.
    sidecar.write_text(f"{digest}  {zip_path.name}\n", encoding="utf-8",
                       newline="\n")
    # Verify the sidecar against the archive as actually written.
    written_digest, written_name = sidecar.read_text(encoding="utf-8").split()
    if (written_digest != hashlib.sha256(zip_path.read_bytes()).hexdigest()
            or written_name != zip_path.name):
        raise BuildError(f"checksum verification failed for {zip_path}")
    print(f"ZIP:      {zip_path}")
    print(f"SHA-256:  {sidecar}")
    print(f"version:  {version}")
    print(f"revision: {sha}")
    print(f"target:   {TARGET}")
    print(f"digest:   {digest}")
    return zip_path


def main() -> int:
    ap = argparse.ArgumentParser(
        description="Build the portable Windows x64 release-candidate ZIP "
                    "and SHA-256 from an exact committed revision (#77). "
                    "Local-only: never tags, pushes or publishes.")
    ap.add_argument("--out-dir", metavar="DIR", required=True,
                    help="directory for the ZIP and its .sha256 sidecar")
    ap.add_argument("--revision", metavar="REV", default="HEAD",
                    help="commit or local tag to build (default: HEAD); "
                         "must equal the checkout, with a clean tree")
    ap.add_argument("--repo-root", metavar="DIR",
                    default=str(Path(__file__).resolve().parents[2]),
                    help="checkout to build (default: this repository)")
    args = ap.parse_args()
    try:
        build(Path(args.repo_root), Path(args.out_dir), args.revision)
    except BuildError as exc:
        print(f"Build failed: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
