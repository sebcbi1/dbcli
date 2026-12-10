package cassandra

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
)

// The adapter: database/sql connections share one gocql session, which pools its own
// connections. CQL has no transactions and dbcli sends no prepared statements.

var errNoTx = errors.New("cassandra: CQL has no transactions")

type connector struct {
	cluster *gocql.ClusterConfig
	mu      sync.Mutex
	session *gocql.Session
}

func (c *connector) Connect(context.Context) (sqldriver.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil || c.session.Closed() {
		s, err := c.cluster.CreateSession()
		if err != nil {
			return nil, err
		}
		c.session = s
	}
	return &conn{s: c.session, keyspace: c.cluster.Keyspace}, nil
}

func (c *connector) Driver() sqldriver.Driver { return openless{} }

// openless satisfies sql.DB.Driver; connections come from the connector only.
type openless struct{}

func (openless) Open(string) (sqldriver.Conn, error) {
	return nil, errors.New("cassandra: open through the connector")
}

// Close is called by sql.DB.Close.
func (c *connector) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != nil {
		c.session.Close()
	}
	return nil
}

type conn struct {
	s        *gocql.Session
	keyspace string
}

// Keyspace is the session's keyspace, read by the schema catalog through sql.Conn.Raw:
// CQL has no query for it, and USE is refused by gocql, so it never changes.
func (c *conn) Keyspace() string { return c.keyspace }

func (c *conn) Prepare(string) (sqldriver.Stmt, error) {
	return nil, errors.New("cassandra: prepared statements are not supported")
}
func (c *conn) Close() error                 { return nil } // the session belongs to the connector
func (c *conn) Begin() (sqldriver.Tx, error) { return nil, errNoTx }

func (c *conn) Ping(ctx context.Context) error {
	if c.s.Closed() {
		return sqldriver.ErrBadConn
	}
	return c.s.Query("SELECT release_version FROM system.local").WithContext(ctx).Exec()
}

func values(args []sqldriver.NamedValue) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a.Value
	}
	return out
}

func (c *conn) ExecContext(ctx context.Context, q string, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	if err := c.s.Query(q, values(args)...).WithContext(ctx).Exec(); err != nil {
		return nil, err
	}
	return sqldriver.ResultNoRows, nil // CQL reports no affected-row count
}

func (c *conn) QueryContext(ctx context.Context, q string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	iter := c.s.Query(q, values(args)...).WithContext(ctx).Iter()
	cols := iter.Columns()
	if len(cols) == 0 { // a statement without rows, or an error
		return &rows{}, iter.Close()
	}
	r := &rows{iter: iter, cols: cols}
	for _, col := range cols {
		// gocql scans a tuple into one target per element.
		elems := []gocql.TypeInfo{col.TypeInfo}
		if t, ok := col.TypeInfo.(gocql.TupleTypeInfo); ok {
			elems = t.Elems
		}
		r.width = append(r.width, len(elems))
		for _, e := range elems {
			// **T: gocql sets the inner pointer to nil for a NULL, where a *T would get a zero value.
			r.dest = append(r.dest, reflect.New(reflect.PointerTo(reflect.TypeOf(e.Zero()))).Interface())
		}
	}
	return r, nil
}

type rows struct {
	iter  *gocql.Iter
	cols  []gocql.ColumnInfo
	dest  []any // scan targets, several for a tuple column
	width []int // targets per column
}

func (r *rows) Columns() []string {
	out := make([]string, len(r.cols))
	for i, c := range r.cols {
		out[i] = c.Name
	}
	return out
}

// ColumnTypeDatabaseTypeName names only the types output treats apart.
func (r *rows) ColumnTypeDatabaseTypeName(i int) string {
	switch r.cols[i].TypeInfo.Type() {
	case gocql.TypeBlob:
		return "BLOB"
	case gocql.TypeDate:
		return "DATE"
	}
	return ""
}

func (r *rows) Close() error {
	if r.iter == nil {
		return nil
	}
	return r.iter.Close()
}

func (r *rows) Next(dest []sqldriver.Value) error {
	if r.iter == nil || !r.iter.Scan(r.dest...) {
		if r.iter != nil {
			if err := r.iter.Close(); err != nil {
				return err
			}
		}
		return io.EOF
	}
	k := 0
	for i, w := range r.width {
		if _, tuple := r.cols[i].TypeInfo.(gocql.TupleTypeInfo); tuple {
			elems := make([]any, w)
			null := true
			for j := range elems {
				elems[j] = deref(r.dest[k+j])
				null = null && elems[j] == nil
			}
			dest[i] = elems
			if null { // shortcut: a tuple of NULLs shows as NULL, the scan cannot tell them apart
				dest[i] = nil
			}
		} else {
			dest[i] = text(r.cols[i].TypeInfo.Type(), deref(r.dest[k]))
		}
		k += w
	}
	return nil
}

// text writes a time of day and a duration as cqlsh does: 08:09:10.123000000, 1mo2d1h30m0s.
func text(t gocql.Type, v any) any {
	switch x := v.(type) {
	case time.Duration:
		if t == gocql.TypeTime {
			return fmt.Sprintf("%02d:%02d:%02d.%09d", x/time.Hour, x/time.Minute%60, x/time.Second%60, x%time.Second)
		}
	case gocql.Duration:
		var b strings.Builder
		if x.Months != 0 {
			fmt.Fprintf(&b, "%dmo", x.Months)
		}
		if x.Days != 0 {
			fmt.Fprintf(&b, "%dd", x.Days)
		}
		if x.Nanoseconds != 0 || b.Len() == 0 {
			b.WriteString(time.Duration(x.Nanoseconds).String())
		}
		return b.String()
	}
	return v
}

// deref turns a scanned **T into its value, or nil for NULL.
func deref(d any) any {
	p := reflect.ValueOf(d).Elem()
	if p.IsNil() {
		return nil
	}
	return p.Elem().Interface()
}
