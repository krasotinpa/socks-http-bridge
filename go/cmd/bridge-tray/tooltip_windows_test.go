package main

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"
)

// The real NOTIFYICONDATAW on x64 is 976 bytes: the C union {UINT uTimeout;
// UINT uVersion;} is ONE uint32. fyne.io/systray v1.12.2 models it as two
// consecutive uint32, making unsafe.Sizeof 984 and shifting every field after
// szInfo by 4; a cbSize the shell recognises for no version falls back to the
// legacy 64-TCHAR tip cap (issue #103). Pin the layout so a future "cleanup"
// that splits the union back into two fields fails here.
func TestNotifyIconDataLayout(t *testing.T) {
	if got := unsafe.Sizeof(notifyIconData{}); got != 976 {
		t.Fatalf("sizeof(notifyIconData) = %d, want 976 (single-field union)", got)
	}
	for _, o := range []struct {
		name      string
		got, want uintptr
	}{
		{"Tip", unsafe.Offsetof(notifyIconData{}.Tip), 40},
		{"TimeoutOrVersion", unsafe.Offsetof(notifyIconData{}.TimeoutOrVersion), 816},
		{"InfoTitle", unsafe.Offsetof(notifyIconData{}.InfoTitle), 820},
		{"GuidItem", unsafe.Offsetof(notifyIconData{}.GuidItem), 952},
		{"BalloonIcon", unsafe.Offsetof(notifyIconData{}.BalloonIcon), 968},
	} {
		if o.got != o.want {
			t.Errorf("offsetof %s = %d, want %d", o.name, o.got, o.want)
		}
	}
}

func TestFillTip(t *testing.T) {
	// The maintainer's 92-unit four-line text copies fully, NUL-terminated.
	text := "Socks HTTP Bridge — Running\n🟢 127.0.0.1:8118\n🟢 172.23.32.1:8118\n🟢 Upstream 127.0.0.1:9090"
	units := utf16.Encode([]rune(text))
	if len(units) != 92 {
		t.Fatalf("test text = %d UTF-16 units, want 92", len(units))
	}
	var tip [128]uint16
	fillTip(&tip, text)
	for i, u := range units {
		if tip[i] != u {
			t.Fatalf("tip[%d] = %d, want %d", i, tip[i], u)
		}
	}
	if tip[len(units)] != 0 {
		t.Errorf("tip[%d] = %d, want NUL terminator", len(units), tip[len(units)])
	}

	// Overlong text is capped at 127 units + NUL and never overflows szTip[128].
	long := make([]rune, 200)
	for i := range long {
		long[i] = 'a'
	}
	var tip2 [128]uint16
	fillTip(&tip2, string(long))
	for i := 0; i < 127; i++ {
		if tip2[i] != 'a' {
			t.Fatalf("tip2[%d] = %d, want 'a'", i, tip2[i])
		}
	}
	if tip2[127] != 0 {
		t.Errorf("tip2[127] = %d, want NUL terminator", tip2[127])
	}
}

// fillTip must not leave a lone high surrogate when the 127-unit cap lands
// mid surrogate pair: 126 BMP units + an emoji (2 units) caps to 127, whose
// last unit is the emoji's high surrogate; drop it so szTip stays valid UTF-16.
func TestFillTipDropsLoneHighSurrogateAtCap(t *testing.T) {
	text := strings.Repeat("a", 126) + "🟢"
	units := utf16.Encode([]rune(text))
	if len(units) != 128 {
		t.Fatalf("test text = %d UTF-16 units, want 128", len(units))
	}
	var tip [128]uint16
	fillTip(&tip, text)
	for i := 0; i < 126; i++ {
		if tip[i] != 'a' {
			t.Fatalf("tip[%d] = %d, want 'a'", i, tip[i])
		}
	}
	if tip[126] != 0 {
		t.Errorf("tip[126] = %d, want NUL after dropping the lone high surrogate", tip[126])
	}
	if tip[127] != 0 {
		t.Errorf("tip[127] = %d, want untouched zero", tip[127])
	}
}
