package repl

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// handler is a fake MetaHandler that owns the lines it is given.
type handler struct {
	name  string
	owns  string
	calls *[]string
	err   error
}

func (h handler) Run(_ context.Context, line string, _ *Session, out io.Writer) (MetaResult, bool, error) {
	*h.calls = append(*h.calls, h.name)
	if line != h.owns {
		return MetaResult{}, false, nil
	}
	io.WriteString(out, h.name)
	return MetaResult{Notice: h.name}, true, h.err
}

func TestChain(t *testing.T) {
	var calls []string
	boom := errors.New("boom")
	c := Chain(handler{"saved", `\s`, &calls, nil}, handler{"meta", `\dt`, &calls, boom}, handler{"last", `\dt`, &calls, nil})

	res, ok, err := c.Run(context.Background(), `\dt`, &Session{}, io.Discard)
	if !ok || res.Notice != "meta" || err != boom {
		t.Fatalf("got %+v %v %v", res, ok, err)
	}
	if want := []string{"saved", "meta"}; !equal(calls, want) {
		t.Fatalf("calls %v, want %v (stop at the first handled)", calls, want)
	}

	calls = nil
	if _, ok, err := c.Run(context.Background(), `\zz`, &Session{}, io.Discard); ok || err != nil {
		t.Fatalf("unknown line: handled=%v err=%v", ok, err)
	}
	if len(calls) != 3 {
		t.Fatalf("unknown line asked %v", calls)
	}
	if _, ok, _ := Chain().Run(context.Background(), `\dt`, &Session{}, io.Discard); ok {
		t.Fatal("empty chain handled a line")
	}
}

func TestRenderOptions(t *testing.T) {
	th, err := tui.NewTheme("dark", true)
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{Output: output.Options{Format: output.FormatTable, NullText: "<null>"}, Width: 100, theme: th}

	o := s.RenderOptions()
	if !o.Terminal || !o.Footer || o.Width != 100 || !reflect.DeepEqual(o.Styles, th.Output()) || o.NullText != "<null>" {
		t.Fatalf("terminal options: %+v", o)
	}

	s.OutFile = "out.txt"
	s.Output.Footer = false
	o = s.RenderOptions()
	if o.Terminal || o.Footer || o.Width != 0 || !reflect.DeepEqual(o.Styles, output.Styles{}) || o.NullText != "<null>" {
		t.Fatalf("file options: %+v", o)
	}
	s.Output.Footer = true
	if !s.RenderOptions().Footer {
		t.Fatal("file options drop Footer from Session.Output")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
