"""Tests for scripts/make_syso.py and the committed Win32 icon resource (#105).

Tooling suite: self-contained, no application import. The generator writes
into a tmp path (monkeypatched SYSO); regeneration is pinned byte-identical
to the committed .syso the Go linker embeds into bridge-tray.exe. A second
test parses the committed .syso independently of the generator and
reconstructs the ICO from its RT_ICON/RT_GROUP_ICON resources, pinned to the
literal SHA-256 of assets/bridge.ico -- the same independent oracle as the
Go TestEmbeddedIconMatchesCommittedAsset. No repo file is written by these
tests.
"""

import hashlib
import importlib.util
import struct
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parents[2]
_spec = importlib.util.spec_from_file_location(
    "make_syso", REPO_ROOT / "scripts" / "make_syso.py")
assert _spec is not None and _spec.loader is not None
make_syso = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(make_syso)

ICO = REPO_ROOT / "go" / "internal" / "trayapp" / "assets" / "bridge.ico"
SYSO = REPO_ROOT / "go" / "cmd" / "bridge-tray" / "rsrc_windows_amd64.syso"
# The canonical bridge.ico digest, pinned literally (same oracle as the Go
# embed test): drifting the asset or the resource fails here.
WANT_SHA256 = "19941ddd02a37b990014eddf723eaaa692a5c5ca132b2f1fe5320c01306e5a75"
RT_ICON, RT_GROUP_ICON = 3, 14
ResourceTree = dict[int, "bytes | ResourceTree"]


def test_regeneration_matches_committed_syso(
        tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    # Regenerating reproduces exactly the resource the Go builds link in.
    out = tmp_path / "rsrc_windows_amd64.syso"
    monkeypatch.setattr(make_syso, "SYSO", out)
    make_syso.main()
    assert out.read_bytes() == SYSO.read_bytes()


def _resources(rsrc01: bytes, rsrc02: bytes) -> dict[int, dict[int, bytes]]:
    """Walk the COFF resource tree: type ID -> resource ID -> payload.

    Independent of the generator: reads the committed .syso's directory
    entries directly and collapses the single language level. Leaf
    OffsetToData values are the stored relocation addends -- offsets into
    .rsrc$02 -- so no relocation resolution is needed for a single-object
    resource.
    """
    def directory(off: int) -> ResourceTree:
        named, ids = struct.unpack_from("<HH", rsrc01, off + 12)
        assert named == 0, "string-named resources are not used"
        out: ResourceTree = {}
        for i in range(ids):
            name, target = struct.unpack_from("<II", rsrc01, off + 16 + 8 * i)
            assert name & 0x80000000 == 0, "unexpected string name"
            if target & 0x80000000:
                out[name] = directory(target & 0x7FFFFFFF)
            else:
                rva, size = struct.unpack_from("<II", rsrc01, target)
                out[name] = rsrc02[rva:rva + size]
        return out

    flat: dict[int, dict[int, bytes]] = {}
    for typ, ids in directory(0).items():
        assert isinstance(ids, dict)
        flat[typ] = {}
        for rid, langs in ids.items():
            assert isinstance(langs, dict) and len(langs) == 1
            payload = next(iter(langs.values()))
            assert isinstance(payload, bytes)
            flat[typ][rid] = payload
    return flat


def test_syso_resources_reconstruct_bridge_ico() -> None:
    data = SYSO.read_bytes()
    machine, nsections = struct.unpack_from("<HH", data, 0)
    assert machine == 0x8664, "the resource must target windows/amd64"
    sections: dict[str, tuple[int, int]] = {}
    for i in range(nsections):
        off = 20 + 40 * i
        name = data[off:off + 8].rstrip(b"\0").decode("ascii")
        size, raw = struct.unpack_from("<II", data, off + 16)
        sections[name] = (raw, size)
    raw01, size01 = sections[".rsrc$01"]
    raw02, size02 = sections[".rsrc$02"]
    res = _resources(data[raw01:raw01 + size01], data[raw02:raw02 + size02])

    icons = res[RT_ICON]
    groups = res[RT_GROUP_ICON]
    assert len(groups) == 1, "exactly one icon group for IconLocation=exe,0"
    group = next(iter(groups.values()))
    reserved, typ, count = struct.unpack_from("<HHH", group, 0)
    assert (reserved, typ) == (0, 1)
    assert count == len(icons) == 7

    # Rebuild the ICO from the resource payloads, in group order.
    ico = bytearray(struct.pack("<HHH", 0, 1, count))
    offset = 6 + 16 * count
    payloads = bytearray()
    for i in range(count):
        entry = group[6 + 14 * i:6 + 14 * (i + 1)]
        width, height, colours, reserved1, planes, bitcount, size, rid = \
            struct.unpack("<BBBBHHIH", entry)
        assert (reserved1, planes, bitcount) == (0, 0, 32)
        assert rid in icons and len(icons[rid]) == size
        ico += struct.pack("<BBBBHHII", width, height, colours, reserved1,
                           planes, bitcount, size, offset)
        payloads += icons[rid]
        offset += size
    ico += payloads
    rebuilt = bytes(ico)
    assert hashlib.sha256(rebuilt).hexdigest() == WANT_SHA256
    assert rebuilt == ICO.read_bytes()
