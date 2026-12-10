> **Amended by [ADR-0006](0006-go-only-edition.md):** the Go edition becomes
> the only edition (spec #89). The portable semantics below stand; the
> "optional" framing and the Python-coexistence clauses are historical.

# Optional portable Go edition for Windows x64

ADR-0002 (pure Python, no exe) and ADR-0003 (source-only distribution) remain
the decisions for the Python edition. Spec #71 adds an **optional** portable
Go edition: a console-free Windows x64 tray executable that runs from any
writable folder — no Python, Go, uv, elevation, downloads or installation.
Moving the folder carries its settings and logs.

The Go edition lives in the `go/` subdirectory as ONE module
`github.com/krasotinpa/socks-http-bridge/go` (`go.mod` at `go/`), packages
`cmd/` + `internal/`. The tray toolkit is `fyne.io/systray` (the maintained
fork of getlantern/systray): no installed runtime, no sidecar service, no
runtime download. Dependencies stay minimal — stdlib plus the tray toolkit.

Portable state follows the executable (`os.Executable()`), never the
launching working directory: Config (JSON) and a bounded rotating log
(2 MB, two backups — the Python `RotatingFileHandler` semantics) live next
to the exe. First launch writes the loopback-only defaults (Listener
`127.0.0.1:8118`, Upstream `127.0.0.1:9090`); existing or malformed Config is
never replaced with defaults. Unusable data or unwritable storage produces
an actionable visible error (`MessageBoxW` via user32/syscall) even when the
log could not open. No profile fallback, no registry/Startup changes, no
Autostart, no security-policy changes.

The single-instance guard is the existing Python session mutex
`Local\SocksHttpBridgeTray` (tray.py), acquired before binding or mutating
state. The first instance wins; a second Go instance explains visibly and
exits without touching the incumbent; Python running second keeps its
log-only behavior. Exit releases the guard.

The AV false-positive risk ADR-0002 rejected is real for an unsigned Go
proxy-themed executable: this edition accepts it explicitly, and the
operator manages endpoint protection separately — no automated exclusions.

## Consequences

- The Python runtime, stable installer, packaging, defaults and release
  selection are unchanged; the Go footprint and dependencies are isolated
  under `go/` so Python consumers never see them.
- Distribution amends ADR-0003's source-only clause for this edition only:
  a release ZIP (standalone EXE, instructions, clearly named example Config)
  and its SHA-256 ship alongside the existing Python materials under the
  shared release tag (#77). Updating is manual after Exit and preserves user
  files. The Python edition stays source-only.
- This slice (#73) ships the tray shell with the observable first-run Bridge
  State Stopped and an Exit action. Forwarding (#74), operational states and
  recovery (#75), Settings/Apply (#76) extend the same module — never a
  second `go.mod`.
- Build from `go/`: `go build -ldflags "-H windowsgui" -o bridge-tray.exe
  ./cmd/bridge-tray`. The CI Go job (windows-latest) runs `go vet`, `go test`
  and the build plus an isolated exe smoke; the maintainer's double-click
  acceptance gate (#79) still guards publication.