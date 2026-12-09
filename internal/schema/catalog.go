package schema

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sebcbi1/dbcli/internal/connection"
)

// ErrUnsupported: the driver has no catalog here.
var ErrUnsupported = errors.New("schema: no catalog for this driver")

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type catalog interface {
	scope(ctx context.Context, s queryer) ([]string, error)                       // run on Session
	relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) // run on one pool connection
	databases(ctx context.Context, q queryer) ([]string, error)                   // run on the pool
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
