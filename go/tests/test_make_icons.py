"""Tests for scripts/make_icons.py and the Go tray icon set (issues #68, #90).

Tooling suite: self-contained, no application import. The generator writes
into a tmp dir (monkeypatched ASSETS); regeneration is pinned byte-identical
to the committed Go assets the portable tray embeds. Those embedded assets --
not the generator's own table -- are the external contract, so dropping a
glyph from the generator fails the set comparison. Byte-identity holds for
the Pillow pinned in uv.lock. No repo file is written by these tests.
"""

import importlib.util
import io
from collections import Counter
from pathlib import Path

import pytest
from PIL import Image, ImageDraw

REPO_ROOT = Path(__file__).resolve().parents[2]
_spec = importlib.util.spec_from_file_location(
    "make_icons", REPO_ROOT / "scripts" / "make_icons.py")
assert _spec is not None and _spec.loader is not None
make_icons = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(make_icons)

GO_ASSETS = REPO_ROOT / "go" / "internal" / "trayapp" / "assets"
# The embedded Go assets are the external truth, not the generator's table.
EMBEDDED = sorted(p.name for p in GO_ASSETS.glob("*.ico"))
ICO_SIZES = {(s, s) for s in (16, 24, 32, 48, 64, 128, 256)}
# Bridge State colours pinned literally, independent of the generator and of
# the Python STATE_COLORS the tooling must not import.
STATE_RGB = {"bridge": (0, 160, 0), "stopped": (128, 128, 128),
             "degraded": (230, 160, 0), "error": (200, 0, 0)}
GREEN = (*STATE_RGB["bridge"], 255)


def test_glyphs_match_the_bridge_state_colours() -> None:
    # The self-contained table must stay the canonical Bridge State colours.
    assert make_icons.GLYPHS == STATE_RGB


def test_main_writes_the_go_glyph_set(
        tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(make_icons, "ASSETS", tmp_path)
    make_icons.main()
    assert sorted(p.name for p in tmp_path.glob("*.ico")) == EMBEDDED
    for name in EMBEDDED:
        with Image.open(tmp_path / name) as img:
            assert ICO_SIZES <= set(img.info["sizes"])


def test_regeneration_matches_embedded_go_assets(
        tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    # Regenerating reproduces exactly the assets the Go edition embeds.
    monkeypatch.setattr(make_icons, "ASSETS", tmp_path)
    make_icons.main()
    for name in EMBEDDED:
        assert (tmp_path / name).read_bytes() == \
            (GO_ASSETS / name).read_bytes(), name


def test_scaled_glyph_keeps_base_geometry() -> None:
    # The ICO renders the SAME geometry natively at 256 px (scale x4);
    # downscaled to 64 it must match the PNG glyph's footprint -- one
    # drawing, not a hand-maintained second one.
    base = make_icons.draw_glyph(GREEN)
    scaled = make_icons.draw_glyph(GREEN, scale=4)
    assert scaled.size == (256, 256)
    small = scaled.resize((64, 64), Image.LANCZOS)

    def core(img: Image.Image) -> tuple[tuple[int, ...], int]:
        # alpha >= 128: LANCZOS softens edges, the solid core must match.
        a = img.getchannel("A").point(lambda v: 255 if v >= 128 else 0)
        return a.getbbox(), sum(a.histogram()[1:])

    b_bbox, b_opaque = core(base)
    s_bbox, s_opaque = core(small)
    assert all(abs(a - b) <= 1 for a, b in zip(b_bbox, s_bbox))
    assert abs(b_opaque - s_opaque) <= 0.15 * b_opaque


def test_bundled_bridge_ico_is_running_green_multi_size() -> None:
    data = (GO_ASSETS / "bridge.ico").read_bytes()
    with Image.open(io.BytesIO(data)) as img:
        assert ICO_SIZES <= set(img.info["sizes"])
        big = img.convert("RGBA")  # the native 256 px entry
    assert big.size == (256, 256)
    # Single-colour Running green on transparency (no stray pixels).
    assert {c for _, c in big.getcolors(1 << 20)} == {(0, 0, 0, 0), GREEN}
    alpha = big.getchannel("A").copy()
    ImageDraw.floodfill(alpha, (0, 0), 128)
    assert alpha.histogram()[0] > 0, "solid blob: no enclosed negative space"
    # Legible at the 16 px shortcut size, still Running green.
    small = big.resize((16, 16), Image.LANCZOS)
    px = small.load()
    opaque = [px[x, y][:3] for x in range(16) for y in range(16)
              if px[x, y][3] >= 200]
    assert len(opaque) >= 30, "glyph too thin to read at 16 px"
    # LANCZOS shifts edge pixels; the dominant colour must still be
    # nearest to Running green (same idiom as the tray icon pins).
    palette = {name: (*rgb, 255) for name, rgb in STATE_RGB.items()}
    dominant = Counter(opaque).most_common(1)[0][0]
    nearest = min(palette, key=lambda s: sum(
        (a - b) ** 2 for a, b in zip(dominant, palette[s][:3])))
    assert nearest == "bridge"
