package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/sebcbi1/dbcli/internal/connection"
)

// ErrUnsupported: the driver has no catalog here.
var ErrUnsupported = errors.New("schema: no catalog for this driver")

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type catalog interface {
	scope(ctx context.Context, s queryer) ([]string, error)                        // run on Session
	relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) // run on one pool connection
	databases(ctx context.Context, q queryer) ([]string, error)                    // run on the pool
}

// catalogs maps Driver.Name() to its catalog; each catalog_*.go file adds itself.
var catalogs = map[string]catalog{}

// ListDatabases returns the database names for \l. It is not cached: it is one query on demand.
func ListDatabases(ctx context.Context, c *connection.Conn) ([]string, error) {
	cat, ok := catalogs[c.Driver.Name()]
	if !ok {
		return nil, ErrUnsupported
	}
	return cat.databases(ctx, c.DB)
}

// each runs one catalog query and calls row for each result row; errors name the step.
func each(ctx context.Context, q queryer, step, query string, args []any, row func(scan func(...any) error) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", step, err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", step, err)
	}
	return nil
}

// relset collects relations by schema and name while the per-fact queries fill them.
type relset struct {
	list []*Relation
	by   map[[2]string]*Relation
}

func (s *relset) add(r *Relation) {
	if s.by == nil {
		s.by = map[[2]string]*Relation{}
	}
	s.list = append(s.list, r)
	s.by[[2]string{r.Schema, r.Name}] = r
}

// get returns the relation, or nil for one the relations query did not list.
func (s *relset) get(schema, name string) *Relation { return s.by[[2]string{schema, name}] }

// index appends col to the relation's index name, creating it on its first column;
// rows arrive ordered by index, then column position.
func (r *Relation) index(name, col string, unique, primary bool) {
	if n := len(r.Indexes); n > 0 && r.Indexes[n-1].Name == name {
		r.Indexes[n-1].Columns = append(r.Indexes[n-1].Columns, col)
		return
	}
	r.Indexes = append(r.Indexes, Index{Name: name, Columns: []string{col}, Unique: unique, Primary: primary})
}

// foreignKey appends the column pair to the relation's key name, creating it on its first
// pair; rows arrive ordered by key, then column position.
func (r *Relation) foreignKey(name, refSchema, refTable, col, ref string) {
	if n := len(r.ForeignKeys); n == 0 || r.ForeignKeys[n-1].Name != name {
		r.ForeignKeys = append(r.ForeignKeys, ForeignKey{Name: name, RefSchema: refSchema, RefTable: refTable})
	}
	fk := &r.ForeignKeys[len(r.ForeignKeys)-1]
	fk.Columns = append(fk.Columns, col)
	fk.RefColumns = append(fk.RefColumns, ref)
}

// driverConn calls fn with the driver's own connection, for an adapter driver whose catalog
// facts (Cassandra's keyspace, BigQuery's datasets) have no query. q is the pinned session
// or the pool; anything else (a test double) gives false.
func driverConn(ctx context.Context, q queryer, fn func(dc any) error) (bool, error) {
	c, ok := q.(*sql.Conn)
	if db, isDB := q.(*sql.DB); isDB {
		var err error
		if c, err = db.Conn(ctx); err != nil {
			return true, err
		}
		defer c.Close()
		ok = true
	}
	if !ok {
		return false, nil
	}
	return true, c.Raw(func(dc any) error { return fn(dc) })
}
