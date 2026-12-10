package trayapp

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

// twoListenerStatus is the reference hover example: one serving and one
// failed Listener, reachable Upstream, aggregate Degraded.
func twoListenerStatus() Status {
	return Status{
		State: "Degraded",
		Listeners: []Endpoint{
			{"127.0.0.1:8118", "serving"},
			{"127.0.0.1:8119", "failed to bind"},
		},
		Upstream: Endpoint{"127.0.0.1:9090", "reachable"},
	}
}

func TestTooltipTwoListenerReference(t *testing.T) {
	want := "Socks HTTP Bridge — Degraded\n" +
		"🟢 127.0.0.1:8118\n" +
		"🔴 127.0.0.1:8119\n" +
		"🟢 Upstream 127.0.0.1:9090"
	if got := Tooltip(twoListenerStatus()); got != want {
		t.Fatalf("tooltip = %q, want %q", got, want)
	}
}

func TestTooltipInactiveAndNotProbedAreWhiteNotRed(t *testing.T) {
	cfg := config.Config{Listeners: []string{"127.0.0.1:8118"}, Upstream: "127.0.0.1:9090"}
	want := "Socks HTTP Bridge — Stopped\n⚪ 127.0.0.1:8118\n⚪ Upstream 127.0.0.1:9090"
	if got := Tooltip(stopped(cfg)); got != want {
		t.Fatalf("stopped tooltip = %q, want %q", got, want)
	}
	want = "Socks HTTP Bridge — Starting\n⚪ 127.0.0.1:8118\n⚪ Upstream 127.0.0.1:9090"
	if got := Tooltip(idle(cfg, "pending")); got != want {
		t.Fatalf("pending tooltip = %q, want %q", got, want)
	}
}

func TestTooltipOmitsWholeListenerRowsWithCount(t *testing.T) {
	s := Status{State: "Running", Upstream: Endpoint{"127.0.0.1:9090", "reachable"}}
	for i := 0; i < 20; i++ {
		s.Listeners = append(s.Listeners, Endpoint{fmt.Sprintf("127.0.0.1:%d", 8118+i), "serving"})
	}
	got := Tooltip(s)
	if tipLen(got) > tipMax {
		t.Fatalf("tooltip is %d UTF-16 units, over the %d szTip budget: %q", tipLen(got), tipMax, got)
	}
	lines := strings.Split(got, "\n")
	if lines[0] != "Socks HTTP Bridge — Running" {
		t.Fatalf("header lost: %q", lines[0])
	}
	if lines[len(lines)-1] != "🟢 Upstream 127.0.0.1:9090" {
		t.Fatalf("Upstream line lost: %q", lines[len(lines)-1])
	}
	var dropped int
	if _, err := fmt.Sscanf(lines[len(lines)-2], "…+%d more", &dropped); err != nil {
		t.Fatalf("no omission count before the Upstream line: %q", lines[len(lines)-2])
	}
	kept := lines[1 : len(lines)-2]
	if len(kept)+dropped != 20 {
		t.Fatalf("kept %d + dropped %d != 20 configured Listeners", len(kept), dropped)
	}
	for i, line := range kept {
		if want := fmt.Sprintf("🟢 127.0.0.1:%d", 8118+i); line != want {
			t.Fatalf("kept row %d = %q, want the whole row %q", i, line, want)
		}
	}
}

func TestTooltipShortensOverlongUpstreamVisibly(t *testing.T) {
	long := strings.Repeat("a", 250) + ".example:9090"
	s := Status{
		State:     "Running",
		Listeners: []Endpoint{{"127.0.0.1:8118", "serving"}, {"127.0.0.1:8119", "serving"}},
		Upstream:  Endpoint{long, "reachable"},
	}
	got := Tooltip(s)
	if tipLen(got) > tipMax {
		t.Fatalf("tooltip is %d UTF-16 units, over the %d szTip budget: %q", tipLen(got), tipMax, got)
	}
	if !strings.HasPrefix(got, "Socks HTTP Bridge — Running\n") {
		t.Fatalf("header lost: %q", got)
	}
	if !strings.Contains(got, "🟢 Upstream ") || !strings.Contains(got, "…") {
		t.Fatalf("Upstream line not identifiable or not visibly shortened: %q", got)
	}
	if !strings.Contains(got, "…+2 more") {
		t.Fatalf("both Listener rows must be omitted with a count: %q", got)
	}
}

func TestTooltipNeverSplitsCodePoints(t *testing.T) {
	s := Status{State: "Running", Upstream: Endpoint{"上游🌐.example:9090", "reachable"}}
	for i := 0; i < 12; i++ {
		s.Listeners = append(s.Listeners,
			Endpoint{fmt.Sprintf("例子%d.テスト🚀.example:%d", i, 8118+i), "serving"})
	}
	got := Tooltip(s)
	if tipLen(got) > tipMax {
		t.Fatalf("tooltip is %d UTF-16 units, over the %d szTip budget", tipLen(got), tipMax)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("tooltip split a code point: %q", got)
	}
	if string(utf16.Decode(utf16.Encode([]rune(got)))) != got {
		t.Fatalf("tooltip does not survive the UTF-16 round trip: %q", got)
	}
	if !strings.Contains(got, "Upstream 上游🌐.example:9090") {
		t.Fatalf("Upstream line lost or mangled: %q", got)
	}
}

func TestTooltipChangesWhenDetailChangesUnderSameState(t *testing.T) {
	a, b := twoListenerStatus(), twoListenerStatus()
	b.Listeners[0].Detail, b.Listeners[1].Detail = "failed to bind", "serving"
	if a.State != b.State || a.Label() != b.Label() {
		t.Fatal("reference statuses must share the aggregate state")
	}
	if Tooltip(a) == Tooltip(b) {
		t.Fatal("tooltip must change when endpoint details change under the same aggregate state")
	}
}

func TestTooltipOmissionNoteItselfFitsTheBuffer(t *testing.T) {
	// 1001 long Listener rows: the omission note grows past a fixed
	// reservation, so the budget must reserve the note's actual length.
	long := strings.Repeat("a", 58)
	s := Status{State: "Running", Upstream: Endpoint{"127.0.0.1:9090", "reachable"}}
	for i := 0; i < 1001; i++ {
		s.Listeners = append(s.Listeners, Endpoint{long, "serving"})
	}
	got := Tooltip(s)
	if tipLen(got) > tipMax {
		t.Fatalf("tooltip %d UTF-16 units, want <= %d: %q", tipLen(got), tipMax, got)
	}
	if !strings.Contains(got, "more") || !strings.Contains(got, "Upstream 127.0.0.1:9090") {
		t.Fatalf("omission count or Upstream line lost: %q", got)
	}
}
