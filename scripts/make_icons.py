"""Regenerate the Go tray icon set (maintainer tool, issues #45, #68, #90).

Run from the repo root: uv run python scripts/make_icons.py
Writes the four multi-size ICOs the portable Go tray embeds
(go/internal/trayapp/assets). Self-contained tooling: it imports no
application code. The Python edition's committed PNG/ICO assets are frozen
and loaded as-is; this tool no longer writes them.
"""

from pathlib import Path

from PIL import Image, ImageDraw

ASSETS = (Path(__file__).resolve().parent.parent
          / "go" / "internal" / "trayapp" / "assets")
ICO_SIZES = [(s, s) for s in (16, 24, 32, 48, 64, 128, 256)]

# The Go tray glyph set: file stem -> Bridge State colour (RGB). Mirrors the
# Go status colours; kept here so the tool imports no application package.
GLYPHS = {
    "bridge": (0, 160, 0),       # Running green
    "stopped": (128, 128, 128),  # grey
    "degraded": (230, 160, 0),   # amber
    "error": (200, 0, 0),        # red
}


def draw_glyph(colour: tuple[int, int, int, int],
               scale: int = 1,
               bg: tuple[int, int, int, int] = (0, 0, 0, 0)) -> Image.Image:
    """Suspension-bridge silhouette, mirror-symmetric on a 64x64 canvas.

    Thick strokes stay legible at 16 px tray size; towers rise above the
    cable anchors so the glyph reads as a bridge, not an "M". ``scale``
    renders the same geometry natively at 64*scale px (the ICO is drawn
    at scale=4 so every smaller size downsamples crisply). ``bg`` fills the
    transparent canvas: the Go state icons matte it with their own colour.
    """
    image = Image.new("RGBA", (64 * scale, 64 * scale), bg)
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
    for name, rgb in GLYPHS.items():
        # bridge.ico is byte-identical to the Python asset (black matte,
        # issue #68); the Go state icons matte transparency with their own
        # colour (issue #82). Reproduce each so regeneration is idempotent.
        bg = (0, 0, 0, 0) if name == "bridge" else (*rgb, 0)
        path = ASSETS / f"{name}.ico"
        draw_glyph((*rgb, 255), scale=4, bg=bg).save(
            path, format="ICO", sizes=ICO_SIZES)
        print(f"wrote {path}")


if __name__ == "__main__":
    main()
