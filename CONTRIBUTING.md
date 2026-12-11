# Contributing

Thanks for wanting to improve the Bridge! This guide is the short path for human
contributors. Agents working in this repository follow [AGENTS.md](AGENTS.md),
which documents the same rules in more detail.

## Ground rules

- **Repository artifacts are in English**: code, comments, commit messages,
  issues, pull requests, and docs.
- **The Bridge is a Windows application** — the tray and parts of the test
  suite use Windows APIs. Develop and run the checks on Windows.
- **Domain language**: read [GLOSSARY.md](GLOSSARY.md) before naming things.
  Bridge, Listener, Upstream, Tunnel, Config, and Apply have precise meanings;
  use the glossary's terms.
- **Past decisions**: the [ADR collection](docs/adr/) records why things are
  the way they are. If your change contradicts an ADR, say so in the PR instead
  of silently overriding it.

## Workflow

1. **Features start as an issue.** Open one in
   [GitHub Issues](https://github.com/krasotinpa/socks-http-bridge/issues) so
   scope is agreed before code is written. Small fixes (typos, obvious bugs)
   can go straight to a PR.
2. **Every change lives on its own feature branch.** `main` moves only through
   merged pull requests.
3. **Set up the tooling with [uv](https://docs.astral.sh/uv/)** (Python 3.13
   or newer) and install [Go](https://go.dev/dl/) (the version pinned in
   `go/go.mod` or newer). The application is the Go tray in `go/`; uv
   manages only the Python build tooling and its tests:

   ```
   uv sync
   ```

   `uv sync` creates `.venv` and installs the dev tooling dependencies;
   `uv run <command>` executes inside that environment.
4. **Run the checks before opening or updating a PR**:

   ```
   uv run pytest
   uv run ruff check .
   uv run mypy
   ```

   ```
   cd go
   go vet ./...
   go test ./...
   ```

   Put a summary of what ran and how it ended in the PR body.
5. **Open the PR against `main`.** Merging stays with the maintainer.

The tray exe carries the brand glyph as a Win32 icon resource:
`go/cmd/bridge-tray/rsrc_windows_amd64.syso` is committed, and the Go linker
embeds it into every build (local, CI, portable ZIP), so a shortcut with
`IconLocation=<exe>,0` shows the Bridge icon with no sidecar `.ico`. The
resource is generated from `go/internal/trayapp/assets/bridge.ico` — the
single source of truth — by `uv run python scripts/make_syso.py` (pure
stdlib, no resource compiler). After changing the icon asset (via
`scripts/make_icons.py`), regenerate the resource and update the pinned
SHA-256 literals in `go/tests/test_make_syso.py` and
`go/internal/trayapp/icon_test.go`.

## Scope of a change

- The smallest change that fully solves the task: reuse what exists, no
  unrequested abstractions.
- Implement every behaviour the task asks for, completely, and nothing beyond
  it. A pre-existing bug or a performance concern the task doesn't mention is
  a follow-up to report in the PR, not something to fix in the same change.
- Where the task is ambiguous, implement the reading its wording and the
  surrounding code most directly support, and state the assumption in the PR.

## Tests

- Test external behaviour, not implementation details.
- Keep tests hermetic, like the existing suites: Go tests use tmp dirs,
  ephemeral ports (bind port 0) and private mutex names via
  `BRIDGE_MUTEX_NAME`; Python tooling tests never touch a live Bridge or
  Upstream.
- Size tests like the neighbouring files: roughly one focused test per stated
  behaviour.
