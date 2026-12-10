> **Superseded by [ADR-0006](0006-go-only-edition.md):** the portable Go
> edition becomes the only edition (spec #89). The original text and rationale
> are preserved below.

# Distribution: git install and GitHub Release artifacts, no PyPI, no exe

The Bridge is a Windows-only, pure-Python tray application installed per user
from source (ADR-0002). Publishing to PyPI would add release machinery and a
permanent package name for a tool whose install path is `git clone` plus
`scripts/install.py`; a packaged exe would reintroduce the antivirus
false-positive risk that ADR-0002 rejected. We therefore distribute source only:
the repository is the install source, and each GitHub Release carries the sdist
and wheel built with `uv build` for users who prefer artifacts over a checkout.

ADR-0004 (hosted PowerShell one-liner) amends the update path for end users:
re-running the one-liner replaces `git pull` + installer re-run on the hosted
path; the git install path below remains the contributor path.

## Consequences

- Version identity: the release tag matches the package version in
  `pyproject.toml` (semver); the About window shows the installed version from
  package metadata, the single source of truth.
- Updating means `git pull` and re-running the installer, as in ADR-0002;
  artifact users download a newer sdist/wheel instead. Release artifacts are
  source distributions, not re-downloaded binaries, so this extends ADR-0002
  rather than contradicting it. There is no `pip install socks-http-bridge`
  from PyPI.
- Release creation is a manual, deliberate step (`uv build` + `gh release
  create`), not an automatic publish on every merge.

ADR-0005 (optional portable Go edition) amends the source-only clause
narrowly: the optional Go edition ships as a release ZIP (standalone EXE,
instructions, example Config) with its SHA-256 alongside the existing
sdist/wheel under the shared release tag. The Python edition remains
source-only.
