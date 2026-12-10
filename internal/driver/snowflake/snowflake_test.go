package snowflake

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	sf "github.com/snowflakedb/gosnowflake/v2"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

func TestConfig(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		s                                    config.Settings
		account, host, database, schema, err string
	}{
		{name: "account key", s: config.Settings{Account: "org-acct", Host: "ignored", Database: "SALES/PUBLIC"},
			account: "org-acct", database: "SALES", schema: "PUBLIC"},
		{name: "host is the account", s: config.Settings{Host: "org-acct", Database: "SALES"},
			account: "org-acct", database: "SALES"},
		{name: "full host name", s: config.Settings{Host: "org-acct.privatelink.snowflakecomputing.com"},
			account: "org-acct", host: "org-acct.privatelink.snowflakecomputing.com"},
		{name: "no account", s: config.Settings{}, err: "no Snowflake account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.s.Warehouse, tc.s.Role = "WH", "R"
			c, err := sfConfig(connection.Target{Settings: tc.s})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := fmt.Sprint(c.Account, "|", c.Host, "|", c.Database, "|", c.Schema, "|", c.Warehouse, "|", c.Role)
			want := fmt.Sprint(tc.account, "|", tc.host, "|", tc.database, "|", tc.schema, "|WH|R")
			if got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

func TestIsAuthError(t *testing.T) {
	if !(driver{}).IsAuthError(fmt.Errorf("wrapped: %w", &sf.SnowflakeError{Number: 390100})) {
		t.Error("390100 is an auth error")
	}
	if (driver{}).IsAuthError(&sf.SnowflakeError{Number: 2003}) || (driver{}).IsAuthError(nil) {
		t.Error("other errors are not")
	}
	// No password fails in the driver, with no request sent, and asks for one.
	db, err := driver{}.Open(context.Background(), connection.Target{Settings: config.Settings{Account: "x", User: "me"}, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); !(driver{}).IsAuthError(err) {
		t.Errorf("no password: %v", err)
	}
}
