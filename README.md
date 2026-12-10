# socks-http-bridge

A configurable HTTP→SOCKS5 bridge for Windows, living in the system tray.
Point HTTP-only clients at it and they exit through any SOCKS5 VPN.

[![CI](https://github.com/krasotinpa/socks-http-bridge/actions/workflows/ci.yml/badge.svg)](https://github.com/krasotinpa/socks-http-bridge/actions/workflows/ci.yml)

## Why

Some HTTP-only clients cannot use a SOCKS5 proxy directly: Codex CLI and the
ChatGPT-desktop Codex runtime speak `HTTP(S)_PROXY` reliably, but their reqwest
HTTP client is built without SOCKS support (openai/codex#20844). Many VPN apps,
in turn, expose only a local SOCKS5 proxy — e.g. AdGuard VPN, default
`127.0.0.1:9090`.

The Bridge closes the gap: it exposes local HTTP CONNECT Listeners (default
`127.0.0.1:8118`) and tunnels every connection through the SOCKS5 Upstream with
remote DNS resolution, so `HTTPS_PROXY=http://127.0.0.1:8118` just works — with
any VPN that provides a local SOCKS5 proxy.

## What it does

- One `bridge-tray.exe` process, no console; tray icon shows the Bridge State:
  green — Running, amber — Degraded (a Listener could not bind, the others
  serve), grey — Stopped, red — Error (no Listener bound or Upstream
  unreachable). Hover the icon for Listener and Upstream status; if Windows'
  tooltip limit hides some details, use Open Log for the full diagnostics.
- Tray menu: Start/Stop,
  Settings… (multiple Listeners, SOCKS5 Upstream, Apply on the fly),
  Exit IP Test (public IP, country, city, ASN/org), Open Log, About…
  (version, license, project URL), Exit.
- Config: `config.json` next to the executable — Listeners and Upstream.
  The bounded, rotating log `bridge.log` lives there too.
- Autostart via a one-time user-managed Startup shortcut (see below);
  single-instance guard per Windows session.
- Core: CONNECT tunnels + plain-HTTP forwarding, SOCKS5 with remote DNS
  (ATYP=3), no idle timeout on tunnels (long-lived SSE/WebSocket), correct
  half-close.

## Install

Windows x64. No Python, Go, uv, git or installer needed — the Bridge ships
as a portable ZIP. A VPN with a local SOCKS5 proxy (the Upstream) must be
running — e.g. AdGuard VPN on `127.0.0.1:9090`; any other SOCKS5 address
works too, change it in Settings.

1. Download `socks-http-bridge-portable-<version>-windows-x64.zip` and its
   `.sha256` sidecar from
   [GitHub Releases](https://github.com/krasotinpa/socks-http-bridge/releases).
2. Verify the ZIP before running anything. In PowerShell, from the folder
   holding the ZIP:

   ```
   Get-FileHash .\socks-http-bridge-portable-<version>-windows-x64.zip -Algorithm SHA256
   ```

   The Hash must equal the hex digest in the `.sha256` file.
3. Extract ALL files into a writable folder, e.g. `Documents\Bridge`. Keep
   the files together: Config and log follow the executable, not the
   working directory you launch from.
4. Double-click `bridge-tray.exe`. First launch writes `config.json` with
   loopback-only defaults (Listener `127.0.0.1:8118`, Upstream
   `127.0.0.1:9090`) and starts `bridge.log`. An existing `config.json` is
   never replaced, and an invalid one produces a visible error instead of a
   silent reset.
5. Open Settings… from the tray menu, set your Listeners and Upstream, then
   Apply. Point your HTTP clients at a configured Listener.

The executable is unsigned: SmartScreen or your antivirus may warn about or
quarantine it. That is your endpoint-protection policy at work, not Bridge
behavior — the Bridge never changes antivirus settings or exclusions. The
`README.txt` inside the ZIP covers the full lifecycle.

### Update and rollback

Manual, preserves your data:

1. Exit the Bridge (tray menu → Exit). Active Tunnels drop and clients
   reconnect on their own — update at a convenient moment.
2. Verify the new ZIP against its `.sha256` sidecar.
3. Extract the new ZIP into a separate staging folder.
4. Copy the distribution files — `bridge-tray.exe`, `README.txt`,
   `config.example.json`, `BUILD-INFO.txt` — over the old ones in your
   Bridge folder. Never copy over `config.json` or `bridge.log`: they are
   your data and are not in the ZIP.
5. Double-click `bridge-tray.exe` again. Your Listeners, Upstream and log
   history are picked up unchanged.

Rollback: keep a copy of the previous `bridge-tray.exe` (or the whole
previous folder) before updating. To roll back: Exit, replace the exe with
the previous copy, start again. Config and log are untouched in either
direction.

### Autostart

Autostart is a one-time Startup shortcut you manage yourself — there is no
Autostart setting in Settings:

1. Win+R → `shell:startup` → Enter.
2. Create a shortcut to `bridge-tray.exe` in that folder (right-click →
   New → Shortcut, or right-drag the exe into the folder → "Create
   shortcuts here").

The tray then starts at logon. After moving the Bridge folder, point the
shortcut at the new exe location. To stop autostarting, delete the shortcut.

### Configure clients

Point HTTP-only clients at the Bridge (no `ALL_PROXY`):

```
HTTP_PROXY=http://127.0.0.1:8118
HTTPS_PROXY=http://127.0.0.1:8118
NO_PROXY=localhost,127.0.0.1,::1
```

Verify the exit IP is the VPN's:

```
curl -x http://127.0.0.1:8118 https://api.ipify.org
```

#### WSL clients

In WSL 2 mirrored mode, use the Windows loopback Listener above; no extra
Listener is needed. In NAT mode, run `ip -4 route show default` inside WSL
and note the Windows host address after `via` (not the Linux guest address).
Exit the tray before editing `config.json` next to the executable.
Keep the Windows loopback Listener and add the Windows-side WSL address:

```json
{
  "listeners": ["127.0.0.1:8118", "<WINDOWS-WSL-IP>:8118"],
  "upstream": "127.0.0.1:9090"
}
```

Replace `<WINDOWS-WSL-IP>` with the actual address before relaunching, and
keep your existing Upstream. Point WSL clients' `HTTP_PROXY` and `HTTPS_PROXY`
at `http://<WINDOWS-WSL-IP>:8118`. Bind only the intended interface, not
`0.0.0.0`: this Listener has no client authentication. The Bridge does not
discover WSL addresses or change firewall settings.

### Migrating from the Python edition

The Python edition (source install plus the hosted PowerShell one-liner) is
retired — the portable Go Bridge is the only edition (ADR-0006). Existing
installs migrate manually, once:

1. Exit the Python tray (tray menu → Exit).
2. Install the Go Bridge as above: verify the ZIP, extract it into a
   writable folder.
3. Copy your Listeners and Upstream — including any WSL Listener — from
   `%LOCALAPPDATA%\socks-http-bridge\config.json` into `config.json` next to
   `bridge-tray.exe`. Keep only the `listeners` and `upstream` fields
   (`config.example.json` in the ZIP shows the shape); the Python-only
   fields do not apply.
4. Create the Startup shortcut (see Autostart above).
5. Delete the old app directory `%LOCALAPPDATA%\socks-http-bridge\app` and
   the old `SocksHttpBridge.lnk` Startup shortcut. Delete the whole
   `%LOCALAPPDATA%\socks-http-bridge` directory too once the new Bridge is
   verified and you no longer need the old Config and log.

WSL clients keep their `HTTP_PROXY` target as long as the WSL Listener
address is carried into the new Config.

### Uninstall

1. Tray menu → Exit.
2. Delete the Startup shortcut from the Startup folder (Win+R →
   `shell:startup`), if you created one.
3. Delete the Bridge folder. `config.json` and `bridge.log` live inside it,
   so everything goes with the folder.

### From source (contributors)

See [CONTRIBUTING.md](CONTRIBUTING.md): uv for the Python build tooling, Go
for the application. Build the tray from `go/` with
`go build -ldflags "-H windowsgui" -o bridge-tray.exe ./cmd/bridge-tray`, or
build the release-candidate ZIP with
`uv run python go/scripts/build_portable.py --out-dir <dir> --revision HEAD`.

## Layout

- `go/` — the Bridge: one Go module, `cmd/bridge-tray` + `internal/`.
- `go/portable/` — distribution files shipped in the ZIP (`README.txt`,
  `config.example.json`).
- `go/scripts/build_portable.py` — portable ZIP builder; the version comes
  from `pyproject.toml`.
- `go/testdata/` — fixtures for the isolated-ZIP CI driver.
- `go/tests/` — hermetic Python tooling tests (builder, CI driver, icons,
  icon resource).
- `scripts/make_icons.py` — tray icon generator for the Go assets.
- `scripts/make_syso.py` — Win32 icon resource generator; writes the
  committed `go/cmd/bridge-tray/rsrc_windows_amd64.syso` from `bridge.ico`.
- `pyproject.toml` — dev-only tooling manifest; the single version source.
- `docs/adr/` — architecture decision records.
- `GLOSSARY.md` — domain language.
- `CONTRIBUTING.md` — how to contribute.
- `AGENTS.md` — rules for agents working in this repo.

## License

MIT — see [LICENSE](LICENSE).

## Status

In active development. See [GitHub Releases](https://github.com/krasotinpa/socks-http-bridge/releases)
for released versions: the portable ZIP and its SHA-256 sidecar. Historical
releases keep their original artifacts.
