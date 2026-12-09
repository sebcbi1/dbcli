package completion

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sebcbi1/dbcli/internal/repl"
)

// entry is one completable name: key is the lower-case unquoted name, item what is inserted.
// Source lists are sorted by key, then by Text.
type entry struct {
	key  string
	name string // the unquoted name, for segment matching
	item repl.Item
}

func sortEntries(es []entry) {
	sort.Slice(es, func(i, j int) bool {
		if es[i].key != es[j].key {
			return es[i].key < es[j].key
		}
		return es[i].item.Text < es[j].item.Text
	})
}

// match returns the items of the sources (in rank order) matching prefix: prefix tier, then
// word-segment tier, then substring tier (prefix of two or more runes), at most maxItems, no
// duplicate Text. Each source is sorted, so the append order is the final order.
func match(prefix string, srcs ...[]entry) []repl.Item {
	p := strings.ToLower(prefix)
	out := make([]repl.Item, 0, maxItems)
	add := func(it repl.Item) {
		for _, o := range out {
			if o.Text == it.Text {
				return
			}
		}
		out = append(out, it)
	}
	for _, src := range srcs {
		for i := sort.Search(len(src), func(i int) bool { return src[i].key >= p }); i < len(src) && strings.HasPrefix(src[i].key, p) && len(out) < maxItems; i++ {
			add(src[i].item)
		}
	}
	if p != "" {
		for _, src := range srcs {
			for i := 0; i < len(src) && len(out) < maxItems; i++ {
				if !strings.HasPrefix(src[i].key, p) && segment(src[i].name, p) {
					add(src[i].item)
				}
			}
		}
	}
	if utf8.RuneCountInString(p) >= 2 {
		for _, src := range srcs {
			for i := 0; i < len(src) && len(out) < maxItems; i++ {
				if k := src[i].key; strings.Contains(k, p) && !strings.HasPrefix(k, p) && !segment(src[i].name, p) {
					add(src[i].item)
				}
			}
		}
	}
	return dropExact(out, prefix)
}

// segment: a word of name, starting after '_' or '$' or at a lower-to-upper change, starts with p (lower case).
func segment(name, p string) bool {
	prev := rune(-1)
	for i, r := range name {
		if prev == '_' || prev == '$' || unicode.IsLower(prev) && unicode.IsUpper(r) {
			if len(name)-i >= len(p) && strings.EqualFold(name[i:i+len(p)], p) {
				return true
			}
		}
		prev = r
	}
	return false
}
