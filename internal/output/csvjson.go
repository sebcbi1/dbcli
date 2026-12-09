package output

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// renderCSV streams rows: header first, NULL as an empty field. Cells are
// escaped only on a terminal; a file keeps the real value.
func renderCSV(w io.Writer, src source, o Options) error {
	cw := csv.NewWriter(w)
	rec := make([]string, len(src.cols))
	for i, c := range src.cols {
		rec[i] = c.name
	}
	esc := func(s string) string { return s }
	if o.Terminal {
		esc = EscapeText
	}
	for i := range rec {
		rec[i] = esc(rec[i])
	}
	if err := cw.Write(rec); err != nil {
		return err
	}
	for {
		vals, err := src.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			cw.Flush()
			return err
		}
		for i, v := range vals {
			rec[i] = ""
			if v != nil {
				rec[i] = esc(formatValue(v, src.cols[i].typ, o.Hints))
			}
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// renderJSON streams an array of objects, one per line, in column order.
func renderJSON(w io.Writer, src source, o Options) error {
	keys := make([][]byte, len(src.cols))
	seen := map[string]bool{}
	for i, c := range src.cols {
		k := c.name
		for n := 2; seen[k]; n++ {
			k = c.name + "_" + strconv.Itoa(n)
		}
		seen[k] = true
		keys[i] = jsonString(k)
	}
	bw := bufio.NewWriter(w)
	bw.WriteString("[")
	first := true
	for {
		vals, err := src.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			bw.Flush()
			return err
		}
		if first {
			bw.WriteString("\n{")
		} else {
			bw.WriteString(",\n{")
		}
		first = false
		for i, v := range vals {
			if i > 0 {
				bw.WriteByte(',')
			}
			bw.Write(keys[i])
			bw.WriteByte(':')
			bw.Write(jsonValue(v, src.cols[i].typ, o))
		}
		bw.WriteByte('}')
	}
	if !first {
		bw.WriteByte('\n')
	}
	bw.WriteString("]\n")
	return bw.Flush()
}

func jsonValue(v any, typ string, o Options) []byte {
	switch x := v.(type) {
	case nil:
		return []byte("null")
	case bool:
		return strconv.AppendBool(nil, x)
	case int64:
		return strconv.AppendInt(nil, x, 10)
	case int, int8, int16, int32, uint, uint8, uint16, uint32, uint64:
		return fmt.Append(nil, x)
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return jsonString(formatValue(x, typ, o.Hints))
		}
		return strconv.AppendFloat(nil, float64(x), 'g', -1, 32)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return jsonString(formatValue(x, typ, o.Hints))
		}
		return []byte(formatValue(x, typ, o.Hints))
	case time.Time:
		return jsonString(x.Format(time.RFC3339Nano))
	case []byte:
		if (typ == "JSON" || typ == "JSONB") && json.Valid(x) {
			return compact(x)
		}
	case string:
		if (typ == "JSON" || typ == "JSONB") && json.Valid([]byte(x)) {
			return compact([]byte(x))
		}
	}
	return jsonString(formatValue(v, typ, o.Hints))
}

// compact keeps embedded JSON on one line, with the same DEL/C1 escaping.
func compact(b []byte) []byte {
	var buf bytes.Buffer
	json.Compact(&buf, b)
	return escapeDELC1(buf.Bytes())
}

// jsonString encodes s with encoding/json (HTML characters left alone), then
// writes DEL and C1 as \u00XX so the output is safe on a terminal.
func jsonString(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	// Replace bad UTF-8 first: Go 1.26 writes it as \ufffd, Go 1.27 as a raw U+FFFD.
	enc.Encode(strings.ToValidUTF8(s, "\uFFFD"))
	return escapeDELC1(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

// escapeDELC1 rewrites DEL and C1 characters; only valid inside JSON strings,
// which is the only place they can appear in valid JSON.
func escapeDELC1(b []byte) []byte {
	var out []byte
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			if out == nil {
				out = append(make([]byte, 0, len(b)+8), b[:i]...)
			}
			out = fmt.Appendf(out, `\u%04x`, r)
		} else if out != nil {
			out = append(out, b[i:i+n]...)
		}
		i += n
	}
	if out == nil {
		return b
	}
	return out
}
