"""Tests for scripts/make_icons.py and the bundled bridge.ico (issue #68).

The maintainer tool generates into a tmp dir (monkeypatched ASSETS); the
committed asset is pinned through the same importlib.resources mechanism
the tray uses for its PNGs. No repo file is written by these tests.
"""

import importlib.util
import io
from collections import Counter
from importlib import resources
from pathlib import Path

import pytest
from PIL import Image, ImageDraw

from socks_http_bridge.health import BridgeState
from socks_http_bridge.tray import STATE_COLORS

REPO_ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location(
    "make_icons", REPO_ROOT / "scripts" / "make_icons.py")
assert _spec is not None and _spec.loader is not None
make_icons = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(make_icons)

ICO_SIZES = {(s, s) for s in (16, 24, 32, 48, 64, 128, 256)}
GREEN = (*STATE_COLORS[BridgeState.RUNNING], 255)


def test_main_generates_pngs_and_multi_size_bridge_ico(
        tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(make_icons, "ASSETS", tmp_path)
    make_icons.main()
    for state in BridgeState:
        assert (tmp_path / f"icon-{state.name.lower()}.png").is_file()
    ico = tmp_path / "bridge.ico"
    assert ico.is_file()
    with Image.open(ico) as img:
        assert ICO_SIZES <= set(img.info["sizes"])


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
    data = (resources.files("socks_http_bridge")
            .joinpath("assets", "bridge.ico").read_bytes())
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
    palette = {state: (*rgb, 255) for state, rgb in STATE_COLORS.items()}
    dominant = Counter(opaque).most_common(1)[0][0]
    nearest = min(palette, key=lambda s: sum(
        (a - b) ** 2 for a, b in zip(dominant, palette[s][:3])))
    assert nearest is BridgeState.RUNNING