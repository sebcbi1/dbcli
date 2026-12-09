package highlight

import (
	"testing"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// Success 9: properties 1, 2, 3 and 5 hold for any bytes in every dialect.
func FuzzHighlight(f *testing.F) {
	for _, s := range []string{"select 1 -- x", "/*!40014 SET x=1 */", "select $t$ x $t$", "\\d 'it\nselect 1", "DELIMITER //\nselect 1//",
		"/* a\nb */", "\x1b[2J", "\x1b]52;c;ZXZpbA==\x07", "\x9b31m", "a\rb\x00", "\xff", "select [abc", `select "a`} {
		f.Add(s, uint8(0))
	}
	f.Fuzz(func(t *testing.T, src string, d uint8) {
		if markers.MatchString(src) {
			t.Skip("the source holds a test marker")
		}
		check(t, fake(sqllex.Dialect(int(d)%4)), src)
	})
}
