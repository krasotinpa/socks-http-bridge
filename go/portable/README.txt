Socks HTTP Bridge - portable Bridge for Windows x64
===================================================

A self-contained tray Bridge: no Python, Go, uv, installer, service or
administrator rights. Extract and double-click; the only network traffic
is the proxy traffic you ask for. This file ships inside the release ZIP
next to bridge-tray.exe.

What is in this ZIP
-------------------
  bridge-tray.exe       the Bridge (console-free tray executable)
  README.txt            this file
  config.example.json   example Config; the Bridge never reads this file
  BUILD-INFO.txt        version, source revision and target of this build

The active Config is config.json and the log is bridge.log; both are
created next to the exe at runtime and are NOT part of the distribution.
config.example.json only shows the first-launch defaults.

Verify the download
-------------------
Compare the ZIP against its .sha256 sidecar before running anything.
In PowerShell, from the folder holding the ZIP:

  Get-FileHash .\socks-http-bridge-portable-<version>-windows-x64.zip -Algorithm SHA256

The Hash must equal the hex digest in the .sha256 file.

Start
-----
1. Extract ALL files into a writable folder, e.g. Documents\Bridge.
   Keep the files together: Config and log follow the executable, not
   the working directory you launch from.
2. Double-click bridge-tray.exe. The Bridge icon appears in the tray.
   First launch writes config.json with loopback-only defaults
   (Listener 127.0.0.1:8118, Upstream 127.0.0.1:9090) and starts
   bridge.log. An existing config.json is never replaced, and an
   invalid one produces a visible error instead of a silent reset.
3. Open Settings... from the tray menu to edit the Listeners and the
   Upstream (your VPN's local SOCKS5 address), then Apply. Point your
   HTTP clients at a configured Listener.
4. Tray menu -> Exit IP Test shows the public egress IP, country, city and
   ASN/org the Bridge actually provides: one request through a serving
   Listener and your Upstream, never a direct connection. It needs a
   running Listener and the Upstream reachable; the menu and forwarding
   keep working while it runs.
5. Tray menu -> Open Log opens bridge.log in your Windows default app:
   the exact file next to the exe, even when the folder path has spaces.
   An opening failure shows a visible error. Tray menu -> About... shows
   the build version, the MIT license and the project URL. Both actions
   also work while the Bridge is Stopped and change no Config or traffic.
6. Hover the tray icon for the Bridge State and colored status dots:
   green serving/reachable, red failed to bind/unreachable, white
   inactive/not probed. The tooltip can omit Listener rows to fit
   Windows' limit. Use Open Log for the full endpoint diagnostics.

Only one Bridge runs per Windows session. If another Bridge already
holds the tray (for example a Python install you have not migrated
yet), a second launch explains itself and exits without touching the
running one.

Exit
----
Tray menu -> Exit stops the Bridge, releases the Listeners and the tray
guard, and closes the process. config.json and bridge.log stay in the
folder. To move the Bridge, Exit first, then move the whole folder
(including config.json and bridge.log) and double-click the exe again.

Update (manual, preserves your data)
------------------------------------
1. Exit the Bridge (tray menu -> Exit).
2. Verify the new ZIP against its .sha256 sidecar (see above).
3. Extract the new ZIP into a separate staging folder.
4. Copy the distribution files - bridge-tray.exe, README.txt,
   config.example.json, BUILD-INFO.txt - over the old ones in your
   Bridge folder. Never copy over config.json or bridge.log: they are
   your data, they are not in the ZIP, and replacing distribution files
   must not overwrite them.
5. Double-click bridge-tray.exe again. Your Listeners, Upstream and log
   history are picked up unchanged.

Rollback
---------
Keep a copy of the previous bridge-tray.exe (or the whole previous
folder) before updating. To roll back: Exit, replace bridge-tray.exe
with the previous copy, and start again. config.json and bridge.log are
untouched in either direction, so your settings survive the rollback.

Autostart (one-time Startup shortcut)
-------------------------------------
The Bridge has no Autostart setting; logon autostart is a Startup
shortcut you create once:
1. Win+R, type shell:startup, press Enter.
2. Create a shortcut to bridge-tray.exe in that folder (right-click ->
   New -> Shortcut, or right-drag the exe into the folder and choose
   "Create shortcuts here").
The tray then starts at logon; Config and log stay next to the exe.
After moving the Bridge folder, point the shortcut at the new exe
location. To stop autostarting, delete the shortcut.

Migration from the Python edition
---------------------------------
The Python edition is retired; your settings move manually, once:
1. Exit the Python tray (tray menu -> Exit).
2. Extract this ZIP into a writable folder (see Start above).
3. Copy your Listeners and Upstream from the old Config
   (%LOCALAPPDATA%\socks-http-bridge\config.json) into config.json next
   to bridge-tray.exe - including any WSL Listener. Keep only the
   "listeners" and "upstream" fields (config.example.json shows the
   shape); the Python-only fields do not apply.
4. Create the Startup shortcut (see Autostart above).
5. Delete the old app directory %LOCALAPPDATA%\socks-http-bridge\app
   and the old SocksHttpBridge.lnk Startup shortcut. Delete the whole
   %LOCALAPPDATA%\socks-http-bridge directory too once the new Bridge
   is verified and you no longer need the old Config and log.

Endpoint protection is user-managed
-----------------------------------
This executable is unsigned. Windows SmartScreen or your antivirus may
warn about or quarantine an unsigned proxy-themed executable; that is
your endpoint-protection policy at work, not Bridge behavior. The
Bridge never changes antivirus settings, exclusions or security policy,
and the build tooling makes no AV changes. Whether to allow the file is
your decision, managed in your own endpoint-protection tooling.
