"""Regenerate the Win32 icon resource for bridge-tray.exe (issue #105).

Run from the repo root: uv run python scripts/make_syso.py
Reads go/internal/trayapp/assets/bridge.ico -- the single source of truth
for the brand glyph -- and writes go/cmd/bridge-tray/rsrc_windows_amd64.syso.
The Go linker links that file into every bridge-tray.exe build (local, CI,
portable ZIP) automatically, so a shortcut with IconLocation=<exe>,0 shows
the brand icon with no sidecar .ico. Tray behaviour and the go:embed asset
path are untouched.

Pure-stdlib COFF writer: one RT_ICON per ICO frame (byte-identical copies)
plus one RT_GROUP_ICON describing them, in .rsrc$01/.rsrc$02 sections with
IMAGE_REL_AMD64_ADDR32NB relocations against the .rsrc$02 section symbol.
No resource compiler. Deterministic output (zero timestamps, fixed layout)
so regeneration is byte-identical; pinned by go/tests/test_make_syso.py.
"""

import struct
from pathlib import Path

_ROOT = Path(__file__).resolve().parent.parent
ICO = _ROOT / "go" / "internal" / "trayapp" / "assets" / "bridge.ico"
SYSO = _ROOT / "go" / "cmd" / "bridge-tray" / "rsrc_windows_amd64.syso"

RT_ICON, RT_GROUP_ICON = 3, 14
LANG_EN_US = 0x0409
_SCN = 0x40000040  # IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ
_ADDR32NB = 3      # IMAGE_REL_AMD64_ADDR32NB: the field becomes an RVA
_SUBDIR = 0x80000000  # entry OffsetToData high bit: points to a directory


def _frames(ico: bytes) -> list[tuple[bytes, bytes]]:
    """(16-byte ICO directory entry, frame bytes) pairs, in ICO order."""
    reserved, typ, count = struct.unpack_from("<HHH", ico, 0)
    if (reserved, typ) != (0, 1) or count == 0:
        raise ValueError("not a non-empty ICO file")
    frames = []
    for i in range(count):
        entry = ico[6 + 16 * i:6 + 16 * (i + 1)]
        size, offset = struct.unpack_from("<II", entry, 8)
        if offset + size > len(ico):
            raise ValueError("short ICO frame")
        frames.append((entry, ico[offset:offset + size]))
    return frames


def syso_bytes(ico: bytes) -> bytes:
    """The committed .syso content: a COFF object carrying the ICO frames."""
    frames = _frames(ico)
    n = len(frames)
    # GRPICONDIR + GRPICONDIRENTRYs: the ICO entry without its offset,
    # plus the RT_ICON id (1..n, in ICO order).
    group = struct.pack("<HHH", 0, 1, n) + b"".join(
        entry[:12] + struct.pack("<H", i + 1)
        for i, (entry, _) in enumerate(frames))
    payloads = [data for _, data in frames] + [group]

    # .rsrc$02: the payloads, each DWORD-padded.
    data = bytearray()
    offsets = []
    for payload in payloads:
        offsets.append(len(data))
        data += payload + b"\0" * (-len(payload) % 4)

    # .rsrc$01: root, RT_ICON and RT_GROUP_ICON directories, one language
    # directory per resource, then the data entries. Fixed layout, so all
    # forward offsets are known up front.
    icon_dir = 32                       # root header + 2 entries
    group_dir = icon_dir + 16 + 8 * n   # icon header + n entries

    def lang(i: int) -> int:            # language dir i (n = the group's)
        return group_dir + 24 + 24 * i

    def dent(i: int) -> int:            # data entry i
        return lang(n) + 24 + 16 * i

    tree = bytearray()

    def directory(entries: list[tuple[int, int]]) -> None:
        tree.extend(struct.pack("<IIHHHH", 0, 0, 0, 0, 0, len(entries)))
        for name, target in entries:
            tree.extend(struct.pack("<II", name, target))

    directory([(RT_ICON, _SUBDIR | icon_dir),
               (RT_GROUP_ICON, _SUBDIR | group_dir)])
    directory([(i + 1, _SUBDIR | lang(i)) for i in range(n)])
    directory([(1, _SUBDIR | lang(n))])
    for i in range(n + 1):
        directory([(LANG_EN_US, dent(i))])
    for i, payload in enumerate(payloads):
        # OffsetToData holds the .rsrc$02 offset; the ADDR32NB relocation
        # against the .rsrc$02 section symbol turns it into a final RVA.
        tree.extend(struct.pack("<IIII", offsets[i], len(payload), 0, 0))

    # COFF: header, two section headers, section data, relocations, two
    # static section symbols, empty string table.
    raw01 = 20 + 40 * 2
    raw02 = raw01 + len(tree)
    reloc_off = raw02 + len(data)
    sym_off = reloc_off + 10 * (n + 1)
    out = bytearray(struct.pack("<HHIIIHH", 0x8664, 2, 0, sym_off, 2, 0, 0))

    def section(name: bytes, size: int, raw: int,
                relocs: int, nreloc: int) -> None:
        out.extend(struct.pack("<8sIIIIIIHHI", name, 0, 0, size, raw,
                               relocs, 0, nreloc, 0, _SCN))

    section(b".rsrc$01", len(tree), raw01, reloc_off, n + 1)
    section(b".rsrc$02", len(data), raw02, 0, 0)
    out += tree + data
    for i in range(n + 1):
        out.extend(struct.pack("<IIH", dent(i), 1, _ADDR32NB))
    out.extend(struct.pack("<8sIhHBB", b".rsrc$01", 0, 1, 0, 3, 0))
    out.extend(struct.pack("<8sIhHBB", b".rsrc$02", 0, 2, 0, 3, 0))
    out.extend(struct.pack("<I", 4))
    return bytes(out)


def main() -> None:
    SYSO.write_bytes(syso_bytes(ICO.read_bytes()))
    print(f"wrote {SYSO}")


if __name__ == "__main__":
    main()
