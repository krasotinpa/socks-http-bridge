"""Regenerate the bundled tray icon PNGs and bridge.ico (maintainer tool,
issues #45 and #68).

Run from the repo root: uv run python scripts/make_icons.py
The app itself never draws icons; it loads these static assets.
"""

from pathlib import Path

from PIL import Image, ImageDraw

from socks_http_bridge.health import BridgeState
from socks_http_bridge.tray import STATE_COLORS

ASSETS = (Path(__file__).resolve().parent.parent
          / "src" / "socks_http_bridge" / "assets")
ICO_SIZES = [(s, s) for s in (16, 24, 32, 48, 64, 128, 256)]


def draw_glyph(colour: tuple[int, int, int, int],
               scale: int = 1) -> Image.Image:
    """Suspension-bridge silhouette, mirror-symmetric on a 64x64 canvas.

    Thick strokes stay legible at 16 px tray size; towers rise above the
    cable anchors so the glyph reads as a bridge, not an "M". ``scale``
    renders the same geometry natively at 64*scale px (the ICO is drawn
    at scale=4 so every smaller size downsamples crisply).
    """
    image = Image.new("RGBA", (64 * scale, 64 * scale), (0, 0, 0, 0))
    draw = ImageDraw.Draw(image)

    def box(coords: tuple[int, int, int, int]) -> tuple[int, ...]:
        return tuple(v * scale for v in coords)

    def pts(seq: list[tuple[int, int]]) -> list[tuple[int, int]]:
        return [(x * scale, y * scale) for x, y in seq]

    draw.rectangle(box((2, 42, 61, 50)), fill=colour)           # deck
    draw.rectangle(box((15, 6, 21, 50)), fill=colour)           # left tower
    draw.rectangle(box((42, 6, 48, 50)), fill=colour)           # right tower
    draw.line(pts([(18, 16), (24, 26), (32, 33), (39, 26), (45, 16)]),
              fill=colour, width=5 * scale, joint="curve")      # main cable
    draw.line(pts([(18, 16), (4, 44)]), fill=colour, width=5 * scale)
    draw.line(pts([(45, 16), (59, 44)]), fill=colour, width=5 * scale)
    return image


def main() -> None:
    ASSETS.mkdir(parents=True, exist_ok=True)
    for state in BridgeState:
        path = ASSETS / f"icon-{state.name.lower()}.png"
        draw_glyph((*STATE_COLORS[state], 255)).save(path)
        print(f"wrote {path}")
    # Startup-shortcut icon (issue #68): one static Running-green ICO.
    # Pillow's ICO writer LANCZOS-downsamples the smaller sizes from the
    # native 256 px render.
    ico = ASSETS / "bridge.ico"
    draw_glyph((*STATE_COLORS[BridgeState.RUNNING], 255), scale=4).save(
        ico, format="ICO", sizes=ICO_SIZES)
    print(f"wrote {ico}")


if __name__ == "__main__":
    main()
