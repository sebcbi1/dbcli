//go:build integration

package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	"github.com/sebcbi1/dbcli/internal/testutil/sshd"
)

// Ports from testdata/compose.yml.
var servers = []struct {
	name string
	port int
}{{"mysql8.0", 33080}, {"mysql-latest", 33099}, {"mariadb10.11", 33110}, {"mariadb-latest", 33199}}

const tlsPort = 33098

func settings(port int) config.Settings {
	return config.Settings{
		Driver: "mysql", Host: "127.0.0.1", Port: port,
		User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli", ConnectTimeout: 10,
	}
}

func connect(t *testing.T, s config.Settings) *connection.Conn {
	t.Helper()
	c, err := connection.Connect(context.Background(), s, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func errno(err error) uint16 {
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		return me.Number
	}
	return 0
}

func eachServer(t *testing.T, f func(t *testing.T, port int)) {
	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) { f(t, s.port) })
	}
}

func exec(t *testing.T, c *sql.Conn, q string) {
	t.Helper()
	if _, err := c.ExecContext(context.Background(), q); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func TestConnect(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		c := connect(t, settings(port))
		var v, cipher string
		if err := c.Session.QueryRowContext(context.Background(), "select version()").Scan(&v); err != nil {
			t.Fatal(err)
		}
		var name string
		c.Session.QueryRowContext(context.Background(), "show session status like 'Ssl_cipher'").Scan(&name, &cipher)
		t.Logf("%s, session %s, unset ssl_mode (preferred) cipher=%q", v, c.SessionID, cipher)
	})
}

func TestAuthErrors(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		for _, pw := range []string{"wrong", ""} {
			s := settings(port)
			s.Password = pw
			db, err := driver{}.Open(context.Background(), connection.Target{Settings: s, Timeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			err = db.PingContext(context.Background())
			db.Close()
			if !(driver{}).IsAuthError(err) {
				t.Fatalf("password %q: IsAuthError false for %v", pw, err)
			}
		}
	})
}

// Plain TCP with the server's default plugin (caching_sha2_password on MySQL):
// the library fetches the server's RSA key. Earlier TLS logins may have warmed
// the server's fast-auth cache, so this does not prove the RSA path.
func TestPlainTCPAuth(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		s := settings(port)
		s.SSLMode = "disable"
		connect(t, s)
	})
}

func TestReadOnly(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		ctx := context.Background()
		rw := connect(t, settings(port))
		exec(t, rw.Session, "drop table if exists ro_t, ro_d, ro_new")
		exec(t, rw.Session, "create table ro_t (a int)")
		exec(t, rw.Session, "create table ro_d (a int)")
		s := settings(port)
		s.ReadOnly = true
		ro := connect(t, s)
		exec(t, ro.Session, "select 1")
		_, err := ro.Session.ExecContext(ctx, "insert into ro_t values (1)")
		if err == nil {
			t.Fatal("insert allowed under read-only")
		}
		t.Logf("insert: %d", errno(err))
		for _, q := range []string{"update ro_t set a = 2", "delete from ro_t", "create table ro_new (a int)", "truncate table ro_t", "grant select on dbcli.ro_t to dbcli", "drop table ro_d"} {
			_, err := ro.Session.ExecContext(ctx, q)
			t.Logf("%-40s -> %v", q, err)
		}
		exec(t, ro.Session, "set session transaction read write")
		exec(t, ro.Session, "insert into ro_t values (1)")
	})
}

func TestTLS(t *testing.T) {
	ca, _ := filepath.Abs("../../../testdata/certs/my/ca.pem")
	otherCA, _ := filepath.Abs("../../../testdata/certs/pg/ca.pem")
	for _, c := range []struct {
		host, mode, ca string
		ok             bool
	}{
		{"127.0.0.1", "require", "", true},
		{"127.0.0.1", "verify-ca", ca, true},
		{"localhost", "verify-full", ca, true},
		{"127.0.0.1", "verify-full", ca, false},    // the cert names only localhost
		{"127.0.0.1", "verify-ca", otherCA, false}, // VerifyPeerCertificate through Config.TLS is honored
		{"127.0.0.1", "disable", "", false},        // require_secure_transport=ON
	} {
		t.Run(c.mode+"/"+c.host+"/"+filepath.Base(filepath.Dir(c.ca)), func(t *testing.T) {
			s := settings(tlsPort)
			s.Host, s.SSLMode, s.SSLCA = c.host, c.mode, c.ca
			conn, err := connection.Connect(context.Background(), s, nil)
			if err == nil {
				conn.Close()
			}
			if (err == nil) != c.ok {
				t.Fatalf("err = %v, want ok=%v", err, c.ok)
			}
		})
	}
}

// interrupt runs q, calls Conn.Interrupt after 200 ms and returns the error and
// the time taken.
func interrupt(t *testing.T, c *connection.Conn, q string) (error, time.Duration) {
	ctx := context.Background()
	stmtCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		time.Sleep(200 * time.Millisecond)
		if err := c.Interrupt(ctx, cancel); err != nil {
			t.Errorf("Interrupt: %v", err)
		}
	}()
	start := time.Now()
	rows, err := c.Session.QueryContext(stmtCtx, q)
	if err == nil {
		for rows.Next() {
		}
		err = rows.Err()
		rows.Close()
	}
	return err, time.Since(start)
}

func checkInterrupt(t *testing.T, s config.Settings) {
	c := connect(t, s)
	exec(t, c.Session, "set @marker = 7")
	// SLEEP() alone returns 1 when killed; inside a WHERE the query fails with 1317.
	err, took := interrupt(t, c, "select 1 from dual where sleep(30) = 0")
	if errno(err) != 1317 || took > 2*time.Second {
		t.Fatalf("after %v: %v", took, err)
	}
	var id string
	var marker int
	if err := c.Session.QueryRowContext(context.Background(), "select connection_id(), @marker").Scan(&id, &marker); err != nil {
		t.Fatal(err)
	}
	if id != c.SessionID || marker != 7 {
		t.Fatalf("connection_id %s (was %s), @marker %d", id, c.SessionID, marker)
	}
	// KILL QUERY on an idle session is harmless.
	if err := c.Interrupt(context.Background(), func() {}); err != nil {
		t.Fatalf("Interrupt while idle: %v", err)
	}
}

func TestInterruptKeepsSession(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) { checkInterrupt(t, settings(port)) })
	t.Run("ssh", func(t *testing.T) {
		sshPort, key := sshd.Start(t)
		s := settings(servers[1].port)
		s.SSHHost, s.SSHPort, s.SSHUser, s.SSHKey = "127.0.0.1", sshPort, "tester", key
		checkInterrupt(t, s)
	})
}

func TestInterruptGoneSession(t *testing.T) {
	c := connect(t, settings(servers[1].port))
	err := (driver{}).Interrupt(context.Background(), c.DB, "4000000000")
	if err == nil || errno(err) != 1094 {
		t.Fatalf("KILL QUERY on an unknown id: %v, want 1094 reported", err)
	}
}

// Pins why the driver is a SessionDriver: cancelling the statement context
// closes the connection.
func TestCancelContextKillsSession(t *testing.T) {
	c := connect(t, settings(servers[1].port))
	exec(t, c.Session, "set @marker = 7")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c.Session.ExecContext(ctx, "select 1 from dual where sleep(30) = 0")
	var marker sql.NullInt64
	err := c.Session.QueryRowContext(context.Background(), "select @marker").Scan(&marker)
	if err == nil && marker.Valid {
		t.Fatalf("session survived a cancelled context (marker %v); SessionDriver may be unnecessary", marker)
	}
	t.Logf("after cancel: %v", err)
}

func TestDDLThenSelectStar(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		c := connect(t, settings(port))
		ctx := context.Background()
		exec(t, c.Session, "create temporary table ddl_t (a int)")
		exec(t, c.Session, "insert into ddl_t values (1)")
		cols := func() []string {
			rows, err := c.Session.QueryContext(ctx, "select * from ddl_t")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			cs, _ := rows.Columns()
			return cs
		}
		cols()
		exec(t, c.Session, "alter table ddl_t add column b text")
		if got := cols(); len(got) != 2 {
			t.Fatalf("columns after DDL: %v", got)
		}
	})
}

func TestMultiStatementRefused(t *testing.T) {
	c := connect(t, settings(servers[1].port))
	if _, err := c.Session.ExecContext(context.Background(), "select 1; select 2"); err == nil {
		t.Fatal("Exec accepted two statements")
	}
}

func TestUTF8MB4RoundTrip(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		c := connect(t, settings(port))
		exec(t, c.Session, "create temporary table u (s varchar(20)) character set utf8mb4")
		const want = "café 🐘 ünï"
		if _, err := c.Session.ExecContext(context.Background(), "insert into u values (?)", want); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := c.Session.QueryRowContext(context.Background(), "select s from u").Scan(&got); err != nil || got != want {
			t.Fatalf("got %q, %v", got, err)
		}
	})
}

func TestValueTypes(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		c := connect(t, settings(port))
		exec(t, c.Session, `create temporary table ty (
			i int, bi bigint, bu bigint unsigned, de decimal(5,2), f float, d double,
			vc varchar(5), tx text, bl blob, bn binary(2), vb varbinary(4), js json,
			dt date, dtm datetime, ts timestamp null, tm time, yr year, tb tinyint(1),
			bt bit(4), en enum('a','b'), st set('x','y'), nul int, zd date)`)
		exec(t, c.Session, "set session sql_mode = ''")
		exec(t, c.Session, `insert into ty values (1, 2, 18446744073709551615, 1.25, 1.5, 2.5,
			'v', 't', x'00ff', x'0102', x'ab', '{"a": 1}',
			'2024-01-02', '2024-01-02 03:04:05', '2024-01-02 03:04:05', '03:04:05', 2024, 1,
			b'1010', 'a', 'x,y', null, '0000-00-00')`)
		rows, err := c.Session.QueryContext(context.Background(), "select * from ty")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cts, _ := rows.ColumnTypes()
		vals := make([]any, len(cts))
		ptrs := make([]any, len(cts))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		rows.Next()
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for i, ct := range cts {
			w, ok := wantTypes[ct.Name()]
			got := fmt.Sprintf("%s %T", ct.DatabaseTypeName(), vals[i])
			if !ok || (got != w[0] && got != w[1]) {
				t.Errorf("%s: %s, want %q", ct.Name(), got, w)
			}
		}
		if zd := string(vals[len(vals)-1].([]byte)); zd != "0000-00-00" {
			t.Errorf("zero date %q", zd)
		}
	})
}

// Column -> accepted "DatabaseTypeName GoType" (the second form is MariaDB's).
var wantTypes = map[string][2]string{
	"i": {"INT int64"}, "bi": {"BIGINT int64"}, "bu": {"UNSIGNED BIGINT []uint8"},
	"de": {"DECIMAL []uint8"}, "f": {"FLOAT float32"}, "d": {"DOUBLE float64"},
	"vc": {"VARCHAR []uint8"}, "tx": {"TEXT []uint8"}, "bl": {"BLOB []uint8"},
	"bn": {"BINARY []uint8"}, "vb": {"VARBINARY []uint8"}, "js": {"JSON []uint8", "TEXT []uint8"},
	"dt": {"DATE []uint8"}, "dtm": {"DATETIME []uint8"}, "ts": {"TIMESTAMP []uint8"},
	"tm": {"TIME []uint8"}, "yr": {"YEAR int64"}, "tb": {"TINYINT int64"}, "bt": {"BIT []uint8"},
	"en": {"ENUM []uint8"}, "st": {"SET []uint8"}, "nul": {"INT <nil>"}, "zd": {"DATE []uint8"},
}
