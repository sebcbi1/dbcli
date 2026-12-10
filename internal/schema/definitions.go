package schema

import (
	"context"

	"github.com/sebcbi1/dbcli/internal/connection"
)

// definitionCatalog is the optional catalog side of \d+ <name> (SPEC-meta-commands.md, amendment 2026-12-10):
// the DDL of every object called schema.name, one read per object, never cached.
type definitionCatalog interface {
	definitions(ctx context.Context, q queryer, schemaName, name string) ([]string, error)
}

var definitionCatalogs = map[string]definitionCatalog{}

// Definitions returns the DDL of each object named schemaName.name, as text. A name can hold several
// objects (a range type and its constructor, overloaded functions); a kind with no source of DDL gives
// none. A driver without a definition source returns ErrUnsupported.
func Definitions(ctx context.Context, c *connection.Conn, schemaName, name string) ([]string, error) {
	cat, ok := definitionCatalogs[c.Driver.Name()]
	if !ok {
		return nil, ErrUnsupported
	}
	return cat.definitions(ctx, c.DB, schemaName, name)
}
