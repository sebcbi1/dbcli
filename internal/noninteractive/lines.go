package noninteractive

import (
	"bytes"
	"io"
)

// lineCounter records the offsets of the newlines read through it, so an
// error can name the line of a statement. It keeps only the newlines past the
// last offset asked about.
type lineCounter struct {
	r    io.Reader
	read int   // bytes read so far
	nl   []int // offsets of newlines at or after the last offset passed to at
	line int   // newlines before the last offset passed to at
}

func (c *lineCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	for i, b := 0, p[:n]; ; {
		j := bytes.IndexByte(b[i:], '\n')
		if j < 0 {
			break
		}
		c.nl = append(c.nl, c.read+i+j)
		i += j + 1
	}
	c.read += n
	return n, err
}

// at returns the 1-based line of byte offset off. Offsets must not decrease.
func (c *lineCounter) at(off int) int {
	i := 0
	for i < len(c.nl) && c.nl[i] < off {
		i++
	}
	c.line += i
	c.nl = c.nl[i:]
	return c.line + 1
}
