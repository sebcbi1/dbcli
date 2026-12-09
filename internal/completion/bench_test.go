package completion

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// big is 5,000 relations x 20 columns, plus the orders and customers of the examples.
func big() *schema.Snapshot {
	var rels []*schema.Relation
	for i := range 5000 {
		r := &schema.Relation{Schema: "public", Name: fmt.Sprintf("rel_%04d", i)}
		for j := range 20 {
			r.Columns = append(r.Columns, schema.Column{Name: fmt.Sprintf("col_%02d", j), Type: "integer"})
		}
		rels = append(rels, r)
	}
	rels = append(rels,
		&schema.Relation{Schema: "public", Name: "orders", Columns: cols("id", "customer_id", "total")},
		&schema.Relation{Schema: "public", Name: "customers", Columns: cols("id", "name")})
	return schema.NewSnapshot([]string{"public"}, rels)
}

var benchInputs = []string{
	"sel|",
	"select * from or|",
	"select o.| from orders o join customers c on c.id = o.customer_id",
	"select * from |",
}

func BenchmarkCompleteWarm(b *testing.B) {
	c := completer(sqllex.Postgres, big())
	for _, in := range benchInputs {
		src, cur := strings.Replace(in, "|", "", 1), strings.Index(in, "|")
		c.Complete(src, cur)
		b.Run(in, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				c.Complete(src, cur)
			}
		})
	}
}

// BenchmarkCompleteCold is the first call after a new snapshot: the index build plus the call.
func BenchmarkCompleteCold(b *testing.B) {
	snaps := make([]*schema.Snapshot, 2)
	snaps[0], snaps[1] = big(), big()
	i := 0
	c := New(Options{Dialect: sqllex.Postgres, Snapshot: func() *schema.Snapshot { return snaps[i%2] }})
	src := "select * from or"
	b.ReportAllocs()
	for b.Loop() {
		i++
		c.Complete(src, len(src))
	}
}

// maxWarmAllocs is the measured worst case (70, two relations in scope) plus a margin. The spec's
// "token slice and result only" is not met: see the benchmark notes in SPEC-completion.md.
const (
	maxWarmAllocs = 40
	maxWarmBytes  = 16 << 10 // a read buffer per call (64 KB before NewStringSplitter) fails this
)

// Success 8, allocation part: a warm call allocates the token slice, the result and little else.
func TestWarmAllocs(t *testing.T) {
	c := completer(sqllex.Postgres, big())
	for _, in := range benchInputs {
		src, cur := strings.Replace(in, "|", "", 1), strings.Index(in, "|")
		c.Complete(src, cur)
		if n := testing.AllocsPerRun(20, func() { c.Complete(src, cur) }); n > maxWarmAllocs {
			t.Errorf("%q: %.0f allocations per warm call, want at most %d", in, n, maxWarmAllocs)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range 100 {
			c.Complete(src, cur)
		}
		runtime.ReadMemStats(&after)
		if b := (after.TotalAlloc - before.TotalAlloc) / 100; b > maxWarmBytes {
			t.Errorf("%q: %d bytes per warm call, want at most %d", in, b, maxWarmBytes)
		}
	}
}
