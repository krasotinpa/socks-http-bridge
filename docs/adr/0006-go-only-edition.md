# The portable Go edition becomes the only edition

Spec #89 records the decision: the portable Go edition (ADR-0005) becomes the
only edition of the Bridge. The maintainer acceptance gate #79 closed on the
shared v0.1.4 release (revision `873a17d`): the maintainer accepted the exact
portable ZIP against the full manual checklist, and the release was published
and verified — download digests, Windows CI on the exact bytes, Python stable
resolution. Approval and evidence are recorded in #79. The Go edition had
reached parity for the maintainer's use — forwarding, operational states,
Settings/Apply, Exit IP Test — and passed the isolated Windows CI exercise of
the exact release ZIP. Two editions meant two install/update paths, two CI
pipelines and two documentation sets; every change paid for the coexistence.

This ADR supersedes ADR-0002 (pure Python, no exe), ADR-0003 (source-only
distribution) and ADR-0004 (hosted PowerShell one-liner), and amends ADR-0005:
the optional Go edition becomes the only edition. The superseded ADRs keep
their original text and rationale under a superseded banner. ADR-0001 (HTTP
CONNECT bridge with remote DNS and long-lived Tunnels) stands unchanged: the
Go edition keeps that contract.

This record deletes nothing. The removal itself (spec #89, ticket #92) was
gated on #79 closing — now satisfied — and is followed by the docs rewrite
(#93), the first Go-only release (#94) and the maintainer-machine cutover
(#95).

## What stays

- Python as build tooling only: the portable ZIP builder and its pytest suite,
  the isolated-ZIP CI driver and its tests, the icon generator retargeted to
  the Go tray assets, and uv. A dev-only project manifest remains the single
  version source for the builder and release tags.
- The Go module keeps its location and module path: one `go.mod` at `go/`,
  `github.com/krasotinpa/socks-http-bridge/go`.
- The portable semantics of ADR-0005: Config and the bounded log live next to
  the executable; first launch writes loopback-only defaults; existing or
  malformed Config is never replaced; manual update after Exit preserves user
  files.
- The shared tray mutex `Local\SocksHttpBridgeTray` as the single-instance
  guard.
- Install means download the release ZIP, verify its SHA-256, extract,
  double-click. Autostart is a user-managed Startup shortcut, not a Settings
  feature.

## What goes

- The Python application package and its test suite, the installer, and the
  hosted PowerShell one-liner with its E2E CI job and the app-targeted parts
  of the Python CI matrix.
- sdist/wheel publication, runtime dependencies, package build/publish and the
  console entry point. Channels and the install marker die with the one-liner.
- Releases carry the portable ZIP and its SHA-256 only. Historical releases
  stay untouched. Existing Python installs migrate manually following a
  published guide; there is no auto-migration code.

## Consequences

- The AV false-positive risk ADR-0002 rejected is accepted explicitly, as
  ADR-0005 already did for the Go edition: the executable is unsigned and
  built locally, and the operator manages endpoint protection separately — no
  automated exclusions.
- Decision history stays honest: the superseded ADRs are preserved, not
  deleted, and the coexistence-era spec #71 is closed with a resolution
  pointer to spec #89.
