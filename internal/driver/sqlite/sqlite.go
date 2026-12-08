// Package sqlite registers the "sqlite" driver: SQLite files and in-memory
// databases through modernc.org/sqlite (pure Go).
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() { connection.Register(driver{}) }

type driver struct{}

func (driver) Name() string           { return "sqlite" }
func (driver) Schemes() []string      { return []string{"sqlite"} }
func (driver) Network() bool          { return false }
func (driver) DefaultPort() int       { return 0 }
func (driver) IsAuthError(error) bool { return false } // no authentication

// IsBinary: TEXT arrives as string, so every []byte is a BLOB.
func (driver) IsBinary(string) bool  { return true }
func (driver) IsFloat32(string) bool { return false }

var memID atomic.Int64

// buildDSN returns the file: URI for t. Host, port, user and password are ignored.
func buildDSN(t connection.Target) (string, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(0)") // the sqlite3 shell's default, whatever the library's is
	if t.Database == "" {
		return "", errors.New("no database file given")
	}
	if t.Database == ":memory:" {
		// One shared in-memory database per Connect, so the session and the pool see the same data.
		q.Set("mode", "memory")
		q.Set("cache", "shared")
		return fmt.Sprintf("file:dbcli-%d-%d?%s", os.Getpid(), memID.Add(1), q.Encode()), nil
	}
	p, err := filepath.Abs(t.Database)
	if err != nil {
		return "", fmt.Errorf("database path: %w", err)
	}
	p = filepath.ToSlash(p)
	if runtime.GOOS == "windows" && filepath.VolumeName(p) != "" {
		p = "/" + p // file:///C:/x.db
	}
	switch {
	case t.ReadOnly:
		q.Set("mode", "ro")
	case t.Create:
		q.Set("mode", "rwc")
	default:
		q.Set("mode", "rw") // never create a file by accident
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: q.Encode()}
	if u.Host == "" {
		u.OmitHost = true
	}
	return u.String(), nil
}

func (driver) Open(ctx context.Context, t connection.Target) (*sql.DB, error) {
	dsn, err := buildDSN(t)
	if err != nil {
		return nil, err
	}
	if t.Database != ":memory:" {
		st, err := os.Stat(t.Database)
		switch {
		case errors.Is(err, fs.ErrNotExist) && (!t.Create || t.ReadOnly):
			return nil, fmt.Errorf("database file %q does not exist (use --create to create it)", t.Database)
		case err == nil && st.IsDir():
			return nil, fmt.Errorf("%q is a directory, not a SQLite database", t.Database)
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite opens lazily; read the header now so a non-database file fails here.
	var n int
	if err := db.QueryRowContext(ctx, "select count(*) from sqlite_schema").Scan(&n); err != nil {
		db.Close()
		var se *sqlite.Error
		if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_NOTADB {
			return nil, fmt.Errorf("%q is not a SQLite database", t.Database)
		}
		return nil, err
	}
	return db, nil
}
