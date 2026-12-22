// Package mysqlstore keeps numbered parameters for queries that reuse inputs. All
// values are passed to the MySQL driver separately from the SQL text.
package mysqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"time"

	"github.com/go-sql-driver/mysql"
)

type Pool struct {
	conn *sql.DB
	queries
}
type Tx struct {
	tx *sql.Tx
	queries
}
type queries struct {
	runner interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
}
type Row interface{ Scan(...any) error }

var ErrNoRows = sql.ErrNoRows

type Result int64

func (r Result) RowsAffected() int64 { return int64(r) }
func Connect(ctx context.Context, dsn string) (*Pool, error) {
	c, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	c.ParseTime = true
	c.ClientFoundRows = true
	c.MultiStatements = false
	if c.Params == nil {
		c.Params = map[string]string{}
	}
	c.Params["time_zone"] = "'+00:00'"
	c.Params["group_concat_max_len"] = "16777216"
	connector, err := mysql.NewConnector(c)
	if err != nil {
		return nil, err
	}
	d := sql.OpenDB(connector)
	d.SetMaxOpenConns(20)
	d.SetConnMaxLifetime(4 * time.Minute)
	if err = d.PingContext(ctx); err != nil {
		d.Close()
		return nil, err
	}
	return &Pool{d, queries{d}}, nil
}
func (p *Pool) Begin(ctx context.Context) (Tx, error) {
	t, e := p.conn.BeginTx(ctx, nil)
	return Tx{t, queries{t}}, e
}
func (t Tx) Commit(context.Context) error   { return t.tx.Commit() }
func (t Tx) Rollback(context.Context) error { return t.tx.Rollback() }
func BeginFunc(ctx context.Context, p *Pool, f func(Tx) error) error {
	t, e := p.Begin(ctx)
	if e != nil {
		return e
	}
	defer t.Rollback(ctx)
	if e = f(t); e != nil {
		return e
	}
	return t.Commit(ctx)
}

var param = regexp.MustCompile(`\$[1-9][0-9]*`)

func bind(q string, a []any) (string, []any) {
	var args []any
	q = param.ReplaceAllStringFunc(q, func(k string) string {
		i, _ := strconv.Atoi(k[1:])
		if i > len(a) {
			return k
		}
		v := a[i-1]
		switch x := v.(type) {
		case []int64:
			b, _ := json.Marshal(x)
			v = string(b)
		case json.RawMessage:
			v = string(x)
		}
		args = append(args, v)
		return "?"
	})
	return q, args
}
func (q queries) Query(ctx context.Context, s string, a ...any) (*sql.Rows, error) {
	s, a = bind(s, a)
	return q.runner.QueryContext(ctx, s, a...)
}
func (q queries) QueryRow(ctx context.Context, s string, a ...any) Row {
	s, a = bind(s, a)
	return q.runner.QueryRowContext(ctx, s, a...)
}
func (q queries) Exec(ctx context.Context, s string, a ...any) (Result, error) {
	s, a = bind(s, a)
	r, e := q.runner.ExecContext(ctx, s, a...)
	if e != nil {
		return 0, e
	}
	n, e := r.RowsAffected()
	return Result(n), e
}

type scanFunc func(...any) error

func (f scanFunc) Scan(out ...any) error { return f(out...) }

// WriteRow runs a single-row mutation and an explicit lookup under the same
// lock. INSERT callers can reference the generated key with LAST_INSERT_ID().
func (t Tx) WriteRow(ctx context.Context, write, read string, a ...any) Row {
	return scanFunc(func(out ...any) error {
		r, e := t.Exec(ctx, write, a...)
		if e != nil {
			return e
		}
		if r == 0 {
			return ErrNoRows
		}
		return t.QueryRow(ctx, read, a...).Scan(out...)
	})
}
func (p *Pool) WriteRow(ctx context.Context, write, read string, a ...any) Row {
	return scanFunc(func(out ...any) error {
		return BeginFunc(ctx, p, func(t Tx) error { return t.WriteRow(ctx, write, read, a...).Scan(out...) })
	})
}
func (q queries) InsertID(ctx context.Context, s string, a ...any) Row {
	return scanFunc(func(out ...any) error {
		s, a := bind(s, a)
		r, e := q.runner.ExecContext(ctx, s, a...)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			return ErrNoRows
		}
		id, e := r.LastInsertId()
		if e != nil {
			return e
		}
		if len(out) != 1 {
			return fmt.Errorf("expected one ID")
		}
		*(out[0].(*int64)) = id
		return nil
	})
}
func Duplicate(err error) bool {
	var e *mysql.MySQLError
	return errors.As(err, &e) && e.Number == 1062
}
func RowTo[T any](row Row) (T, error) { var v T; err := row.Scan(&v); return v, err }
func RowToStructByPos[T any](row Row) (T, error) {
	var v T
	rv := reflect.ValueOf(&v).Elem()
	a := make([]any, rv.NumField())
	for i := range a {
		a[i] = rv.Field(i).Addr().Interface()
	}
	err := row.Scan(a...)
	return v, err
}
func CollectRows[T any](rows *sql.Rows, scan func(Row) (T, error)) ([]T, error) {
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (p *Pool) Close() { p.conn.Close() }
