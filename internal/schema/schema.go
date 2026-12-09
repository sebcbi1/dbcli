// Package schema keeps an in-memory snapshot of the relations in the current
// database, for completion and meta-commands, without making them wait.
package schema

import (
	"cmp"
	"slices"
	"time"
)

// Kind is the kind of a relation.
type Kind int

const (
	Table Kind = iota
	View
	MaterializedView
	ForeignTable
)

type Column struct {
	Name       string
	Type       string // as the database reports it, e.g. "integer", "varchar(40)", "INTEGER"
	Nullable   bool
	Default    string // SQL text of the default, "" if none
	PrimaryKey bool
}

type Index struct {
	Name    string
	Columns []string
	Unique  bool
	Primary bool
}

type ForeignKey struct {
	Name       string
	Columns    []string
	RefSchema  string
	RefTable   string
	RefColumns []string
}

type Relation struct {
	Schema      string // database name for MySQL, "main" for SQLite
	Name        string
	Kind        Kind
	Columns     []Column
	Indexes     []Index
	ForeignKeys []ForeignKey
}

// Snapshot is immutable once built. Readers never lock.
type Snapshot struct {
	Loaded     time.Time
	SearchPath []string // the scope it was built for: search path, current database, or "main"

	rels  []*Relation
	index map[[2]string]*Relation
}

// NewSnapshot is the one constructor: it sorts rels by schema then name and sets Loaded to now.
func NewSnapshot(searchPath []string, rels []*Relation) *Snapshot {
	rels = slices.Clone(rels)
	slices.SortFunc(rels, func(a, b *Relation) int {
		return cmp.Or(cmp.Compare(a.Schema, b.Schema), cmp.Compare(a.Name, b.Name))
	})
	s := &Snapshot{Loaded: time.Now(), SearchPath: searchPath, rels: rels, index: make(map[[2]string]*Relation, len(rels))}
	for _, r := range rels {
		s.index[[2]string{r.Schema, r.Name}] = r
	}
	return s
}

// Relations returns every relation, sorted by schema then name.
func (s *Snapshot) Relations() []*Relation { return s.rels }

// Lookup resolves one name (SearchPath order, first match wins) or two (schema, name). Names are
// compared exactly; the caller handles quoting and case.
func (s *Snapshot) Lookup(parts ...string) (*Relation, bool) {
	switch len(parts) {
	case 1:
		for _, sch := range s.SearchPath {
			if r, ok := s.index[[2]string{sch, parts[0]}]; ok {
				return r, true
			}
		}
	case 2:
		r, ok := s.index[[2]string{parts[0], parts[1]}]
		return r, ok
	}
	return nil, false
}
