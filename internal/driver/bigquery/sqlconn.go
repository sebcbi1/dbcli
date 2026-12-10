package bigquery

import (
	"context"
	sqldriver "database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"sync"
	"time"

	bq "cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

// The adapter: database/sql connections share one client, which is stateless HTTP. Each
// statement is a query job; dbcli sends no prepared statements and BigQuery's
// multi-statement transactions need a session, which is not kept.

type connector struct {
	project, dataset string
	opts             []option.ClientOption

	mu     sync.Mutex
	client *bq.Client
}

func (c *connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		cl, err := bq.NewClient(ctx, c.project, c.opts...)
		if err != nil {
			return nil, err
		}
		c.client = cl
	}
	return &conn{client: c.client, dataset: c.dataset}, nil
}

func (c *connector) Driver() sqldriver.Driver { return openless{} }

// openless satisfies sql.DB.Driver; connections come from the connector only.
type openless struct{}

func (openless) Open(string) (sqldriver.Conn, error) {
	return nil, errors.New("bigquery: open through the connector")
}

// Close is called by sql.DB.Close.
func (c *connector) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil {
		return c.client.Close()
	}
	return nil
}

type conn struct {
	client  *bq.Client
	dataset string // default dataset, "" for none; "project.dataset" names another project
}

// Dataset is the default dataset as project and dataset, read by the schema catalog
// through sql.Conn.Raw: BigQuery has no query for it.
func (c *conn) Dataset() (project, dataset string) {
	if p, d, ok := strings.Cut(c.dataset, "."); ok {
		return p, d
	}
	if c.dataset == "" {
		return "", ""
	}
	return c.client.Project(), c.dataset
}

// Datasets lists the project's datasets, for \l.
func (c *conn) Datasets(ctx context.Context) ([]string, error) {
	var out []string
	it := c.client.Datasets(ctx)
	for {
		d, err := it.Next()
		if err == iterator.Done {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, d.DatasetID)
	}
}

func (c *conn) Prepare(string) (sqldriver.Stmt, error) {
	return nil, errors.New("bigquery: prepared statements are not supported")
}
func (c *conn) Close() error { return nil } // the client belongs to the connector
func (c *conn) Begin() (sqldriver.Tx, error) {
	return nil, errors.New("bigquery: transactions need a session, which dbcli does not open")
}

// Ping checks the credentials and the project with a dry run, which is free.
func (c *conn) Ping(ctx context.Context) error {
	q := c.query("SELECT 1", nil)
	q.DryRun = true
	_, err := q.Run(ctx)
	return err
}

func (c *conn) query(text string, args []sqldriver.NamedValue) *bq.Query {
	q := c.client.Query(text)
	q.DefaultProjectID, q.DefaultDatasetID = c.Dataset()
	for _, a := range args {
		q.Parameters = append(q.Parameters, bq.QueryParameter{Name: a.Name, Value: a.Value})
	}
	return q
}

// run starts the job and waits for it. A statement cancelled by its context is cancelled
// on the server too: the job would otherwise run (and bill) to the end.
func (c *conn) run(ctx context.Context, text string, args []sqldriver.NamedValue) (*bq.Job, error) {
	job, err := c.query(text, args).Run(ctx)
	if err != nil {
		return nil, err
	}
	status, err := job.Wait(ctx)
	if err == nil {
		err = status.Err()
	}
	if err != nil && ctx.Err() != nil {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = job.Cancel(cctx) // best effort: the statement's own error is the one to report
	}
	return job, err
}

func (c *conn) ExecContext(ctx context.Context, text string, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	job, err := c.run(ctx, text, args)
	if err != nil {
		return nil, err
	}
	if st, ok := job.LastStatus().Statistics.Details.(*bq.QueryStatistics); ok {
		switch st.StatementType {
		case "INSERT", "UPDATE", "DELETE", "MERGE":
			return sqldriver.RowsAffected(st.NumDMLAffectedRows), nil
		}
	}
	return sqldriver.ResultNoRows, nil
}

func (c *conn) QueryContext(ctx context.Context, text string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	job, err := c.run(ctx, text, args)
	if err != nil {
		return nil, err
	}
	it, err := job.Read(ctx)
	if err != nil {
		return nil, err
	}
	// The schema may arrive with the first page only: read one row ahead.
	r := &rows{it: it}
	r.err = it.Next(&r.next)
	if r.err != nil && r.err != iterator.Done {
		return nil, r.err
	}
	r.schema = it.Schema
	return r, nil
}

type rows struct {
	it     *bq.RowIterator
	schema bq.Schema
	next   []bq.Value // the row read ahead
	err    error      // the error of reading it; iterator.Done at the end
}

func (r *rows) Columns() []string {
	out := make([]string, len(r.schema))
	for i, f := range r.schema {
		out[i] = f.Name
	}
	return out
}

// ColumnTypeDatabaseTypeName is the BigQuery type, ARRAY<T> for a repeated field.
func (r *rows) ColumnTypeDatabaseTypeName(i int) string {
	f := r.schema[i]
	if f.Repeated {
		return "ARRAY<" + string(f.Type) + ">"
	}
	return string(f.Type)
}

func (r *rows) Close() error { return nil }

func (r *rows) Next(dest []sqldriver.Value) error {
	if r.err == iterator.Done {
		return io.EOF
	}
	if r.err != nil {
		return r.err
	}
	for i, f := range r.schema {
		dest[i] = value(f, r.next[i])
	}
	r.next = nil
	r.err = r.it.Next(&r.next)
	return nil
}

// value turns a BigQuery value into one output can show: scalars keep a Go type, arrays
// and structs become JSON text.
func value(f *bq.FieldSchema, v bq.Value) any {
	if v == nil {
		return nil
	}
	if f.Repeated || f.Type == bq.RecordFieldType {
		b, err := json.Marshal(jsonValue(f, v, f.Repeated))
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(b)
	}
	return scalar(f.Type, v)
}

func scalar(t bq.FieldType, v bq.Value) any {
	switch x := v.(type) {
	case *big.Rat:
		scale := 9 // NUMERIC
		if t == bq.BigNumericFieldType {
			scale = 38
		}
		return decimal(x, scale)
	case civil.Date, civil.Time, civil.DateTime, *bq.IntervalValue:
		return fmt.Sprint(x)
	case *bq.RangeValue:
		return fmt.Sprintf("[%v, %v)", orUnbounded(x.Start), orUnbounded(x.End))
	}
	return v
}

func orUnbounded(v bq.Value) any {
	if v == nil {
		return "UNBOUNDED"
	}
	return scalar("", v)
}

// decimal writes r with at most scale digits after the point and no trailing zeros.
func decimal(r *big.Rat, scale int) string {
	s := r.FloatString(scale)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// jsonValue builds a value json.Marshal writes as BigQuery shows it: a struct keeps its
// field order, a NUMERIC stays exact.
func jsonValue(f *bq.FieldSchema, v bq.Value, repeated bool) any {
	if v == nil {
		return nil
	}
	if repeated {
		items, _ := v.([]bq.Value)
		out := make([]any, len(items))
		for i, it := range items {
			out[i] = jsonValue(f, it, false)
		}
		return out
	}
	if f.Type == bq.RecordFieldType {
		vals, _ := v.([]bq.Value)
		obj := make(orderedObject, 0, len(f.Schema))
		for i, sub := range f.Schema {
			var sv bq.Value
			if i < len(vals) {
				sv = vals[i]
			}
			obj = append(obj, member{sub.Name, jsonValue(sub, sv, sub.Repeated)})
		}
		return obj
	}
	switch x := scalar(f.Type, v).(type) {
	case []byte, time.Time, bool, int64, float64:
		return x
	case string:
		if f.Type == bq.NumericFieldType || f.Type == bq.BigNumericFieldType {
			return json.Number(x)
		}
		return x
	default:
		return fmt.Sprint(x)
	}
}

type member struct {
	name  string
	value any
}

type orderedObject []member

func (o orderedObject) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(m.name)
		v, err := json.Marshal(m.value)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}
