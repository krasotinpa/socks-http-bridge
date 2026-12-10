package trayapp

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// tipMax is the Windows NOTIFYICONDATAW.szTip budget: 128 UTF-16 units
// including the terminating NUL.
const tipMax = 127

// Status dots, the Python tray's convention: serving/reachable green,
// failed/unreachable red, inactive/not probed white.
const (
	dotOK      = "🟢"
	dotBad     = "🔴"
	dotUnknown = "⚪"
)

func dot(detail string) string {
	switch detail {
	case "serving", "reachable":
		return dotOK
	case "failed to bind", "unreachable":
		return dotBad
	default:
		return dotUnknown
	}
}

func tipLen(s string) int { return len(utf16.Encode([]rune(s))) }

// Tooltip is the native hover text: the Bridge State header, one dot line
// per Listener address (no "Listener" word), then the Upstream line. It
// never exceeds szTip: whole Listener rows are omitted with a count, and a
// very long Upstream address shortens visibly; code points are never split.
func Tooltip(s Status) string {
	header := title + " — " + s.Label()
	upLine := dot(s.Upstream.Detail) + " Upstream " + s.Upstream.Address
	lines := make([]string, len(s.Listeners))
	for i, l := range s.Listeners {
		lines[i] = dot(l.Detail) + " " + l.Address
	}
	join := func(kept int, up string) string {
		parts := []string{header}
		parts = append(parts, lines[:kept]...)
		if kept < len(lines) {
			parts = append(parts, fmt.Sprintf("…+%d more", len(lines)-kept))
		}
		return strings.Join(append(parts, up), "\n")
	}
	if text := join(len(lines), upLine); tipLen(text) <= tipMax {
		return text
	}
	// Reserve room for the omission note (its length grows with the
	// count) plus its two newlines, then keep whole Listener rows.
	note := fmt.Sprintf("…+%d more", len(lines))
	budget := tipMax - tipLen(header) - tipLen(upLine) - tipLen(note) - 2
	kept, used := 0, 0
	for _, line := range lines {
		cost := tipLen(line) + 1
		if used+cost > budget {
			break
		}
		kept++
		used += cost
	}
	addr := []rune(s.Upstream.Address)
	for {
		text := join(kept, upLine)
		if tipLen(text) <= tipMax || len(addr) == 0 {
			return text
		}
		addr = addr[:len(addr)-1]
		upLine = dot(s.Upstream.Detail) + " Upstream " + string(addr) + "…"
	}
}
