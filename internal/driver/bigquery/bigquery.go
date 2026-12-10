// Package bigquery registers the "bigquery" driver: Google BigQuery through its Go client,
// behind a small database/sql adapter (sqlconn.go). host is the project and database the
// default dataset; credentials are Google's Application Default Credentials.
package bigquery

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"

	bq "cloud.google.com/go/bigquery"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() { connection.Register(driver{}) }

type driver struct{}

func (driver) Name() string      { return "bigquery" }
func (driver) Schemes() []string { return []string{"bigquery"} }
func (driver) Network() bool     { return false } // an HTTPS API: no port, TLS keys or SSH tunnel
func (driver) DefaultPort() int  { return 0 }
func (driver) NoPassword()       {}

func (driver) IsBinary(typeName string) bool { return typeName == string(bq.BytesFieldType) }
func (driver) IsFloat32(string) bool         { return false }

// emulatorEnv names the local emulator's host:port, as the emulator documents it; tests use it.
const emulatorEnv = "BIGQUERY_EMULATOR_HOST"

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	// user and password are ignored: [main] may set them for the other profiles.
	project := t.Host
	if project == "" {
		project = bq.DetectProjectID // from the credentials
	}
	var opts []option.ClientOption
	if h := os.Getenv(emulatorEnv); h != "" {
		opts = append(opts, option.WithEndpoint("http://"+h), option.WithoutAuthentication())
	}
	return sql.OpenDB(&connector{project: project, dataset: t.Database, opts: opts}), nil
}

// IsAuthError: no credentials found, or credentials the API refuses (401). A 403 is a
// permission on one resource, not a login failure.
func (driver) IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	var e *googleapi.Error
	if errors.As(err, &e) {
		return e.Code == http.StatusUnauthorized
	}
	msg := err.Error()
	return strings.Contains(msg, "could not find default credentials") || strings.Contains(msg, "oauth2: cannot fetch token")
}
