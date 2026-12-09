package trayapp

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

func checkGlyph(t *testing.T, data []byte, want color.NRGBA) {
	t.Helper()
	// The canonical multi-resolution ICO contains PNG frames. Compare the
	// largest frame's silhouette to the shared Running glyph, not a few pixels.
	frame := func(ico []byte) []byte {
		t.Helper()
		if len(ico) < 6 {
			t.Fatal("missing ICO header")
		}
		for i := 6; i+16 <= 6+16*int(binary.LittleEndian.Uint16(ico[4:6])); i += 16 {
			if i+16 > len(ico) {
				t.Fatal("short ICO directory")
			}
			if ico[i] != 0 || ico[i+1] != 0 {
				continue
			} // 0 encodes 256 px
			offset := int(binary.LittleEndian.Uint32(ico[i+12:]))
			size := int(binary.LittleEndian.Uint32(ico[i+8:]))
			if offset+size > len(ico) {
				t.Fatal("short ICO frame")
			}
			return ico[offset : offset+size]
		}
		t.Fatal("missing 256 px glyph")
		return nil
	}
	got, err := png.Decode(bytes.NewReader(frame(data)))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := png.Decode(bytes.NewReader(frame(icon)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != ref.Bounds() {
		t.Fatal("glyph dimensions changed")
	}
	for y := 0; y < got.Bounds().Dy(); y++ {
		for x := 0; x < got.Bounds().Dx(); x++ {
			pixel := color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA)
			_, _, _, a := ref.At(x, y).RGBA()
			if pixel.A != uint8(a>>8) || (pixel.A == 255 && pixel != want) {
				t.Fatalf("glyph at (%d,%d) = %v; want Bridge silhouette in %v", x, y, pixel, want)
			}
		}
	}
}

func TestStoppedTrayShowsGreyBridge(t *testing.T) {
	checkGlyph(t, stopped(config.Default()).Icon, color.NRGBA{128, 128, 128, 255})
}

func TestEmbeddedIconMatchesPythonAsset(t *testing.T) {
	canonical, err := os.ReadFile(filepath.Join(
		"..", "..", "..", "src", "socks_http_bridge", "assets", "bridge.ico"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(icon, canonical) {
		t.Fatalf("embedded bridge.ico (%d bytes) differs from src/socks_http_bridge/assets/bridge.ico (%d bytes)",
			len(icon), len(canonical))
	}
}
