package highlight

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/tui"
)

// tenKB is mixed SQL: statements, strings, comments and a meta line, about 10 KB.
func tenKB() string {
	chunk := "select o.id, o.total, 'it''s' as s, 42 from orders o -- recent\nwhere o.created_at > now() /* last\nday */ and o.x = $1;\n\\dt\n"
	return strings.Repeat(chunk, 10<<10/len(chunk)+1)[:10<<10]
}

func BenchmarkHighlight10KB(b *testing.B) {
	th, _ := tui.NewTheme("monokai", true)
	h, src := New(th, pg), tenKB()
	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		h.Highlight(src)
	}
}

// Success 8: one 10 KB highlight under 5 ms (3x slack on CI).
func TestHighlightSpeed(t *testing.T) {
	if testing.Short() || raceOn {
		t.Skip("timing gate: skipped in -short and -race runs")
	}
	limit := 5 * time.Millisecond
	if os.Getenv("CI") != "" {
		limit *= 3
	}
	r := testing.Benchmark(BenchmarkHighlight10KB)
	if d := time.Duration(r.NsPerOp()); d > limit {
		t.Errorf("10 KB highlight took %v, want under %v", d, limit)
	}
	t.Logf("%v, %d B/op, %d allocs/op", time.Duration(r.NsPerOp()), r.AllocedBytesPerOp(), r.AllocsPerOp())
}

// Memory gate: tokens are streamed, not collected, so a 10 KB highlight stays near one output buffer.
func TestHighlightAllocs(t *testing.T) {
	th, _ := tui.NewTheme("monokai", true)
	h, src := New(th, pg), tenKB()
	if n := testing.AllocsPerRun(5, func() { h.Highlight(src) }); n > 1000 {
		t.Errorf("10 KB highlight: %.0f allocations, want at most 1000", n)
	}
}
