package cassandra

import (
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
)

func TestText(t *testing.T) {
	for _, c := range []struct {
		typ  gocql.Type
		v    any
		want any
	}{
		{gocql.TypeTime, 8*time.Hour + 9*time.Minute + 10*time.Second + 123*time.Millisecond, "08:09:10.123000000"},
		{gocql.TypeDuration, gocql.Duration{Nanoseconds: int64(90 * time.Minute)}, "1h30m0s"},
		{gocql.TypeDuration, gocql.Duration{Months: 1, Days: 2}, "1mo2d"},
		{gocql.TypeDuration, gocql.Duration{}, "0s"},
		{gocql.TypeInt, 5, 5},
	} {
		if got := text(c.typ, c.v); got != c.want {
			t.Errorf("text(%v, %v) = %v, want %v", c.typ, c.v, got, c.want)
		}
	}
}
