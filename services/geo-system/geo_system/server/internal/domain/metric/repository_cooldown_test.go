package metric

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const cooldownStubDriverName = "metric-cooldown-stub"

var (
	cooldownStubRegister sync.Once
	cooldownStubSequence atomic.Uint64
	cooldownStubScripts  sync.Map
)

type cooldownStubScript struct {
	mu    sync.Mutex
	rows  [][]driver.Value
	query string
	args  []driver.NamedValue
}

type cooldownStubDriver struct{}

func (cooldownStubDriver) Open(name string) (driver.Conn, error) {
	script, ok := cooldownStubScripts.Load(name)
	if !ok {
		return nil, fmt.Errorf("cooldown stub script %q not found", name)
	}
	return &cooldownStubConn{script: script.(*cooldownStubScript)}, nil
}

type cooldownStubConn struct {
	script *cooldownStubScript
}

func (c *cooldownStubConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("cooldown stub does not support prepared statements")
}
func (c *cooldownStubConn) Close() error { return nil }
func (c *cooldownStubConn) Begin() (driver.Tx, error) {
	return nil, errors.New("cooldown stub does not support transactions")
}
func (c *cooldownStubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.script.mu.Lock()
	c.script.query = query
	c.script.args = append([]driver.NamedValue(nil), args...)
	rows := make([][]driver.Value, len(c.script.rows))
	for i := range c.script.rows {
		rows[i] = append([]driver.Value(nil), c.script.rows[i]...)
	}
	c.script.mu.Unlock()
	return &cooldownStubRows{
		columns: []string{"id", "account_id", "status", "started_at", "completed_at", "created_at"},
		rows:    rows,
	}, nil
}

type cooldownStubRows struct {
	columns []string
	rows    [][]driver.Value
	index   int
}

func (r *cooldownStubRows) Columns() []string { return r.columns }
func (r *cooldownStubRows) Close() error      { return nil }
func (r *cooldownStubRows) Next(dest []driver.Value) error {
	if r.index >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.index])
	r.index++
	return nil
}

func newCooldownTestRepository(t *testing.T, rows ...[]driver.Value) (*Repository, *cooldownStubScript) {
	t.Helper()
	cooldownStubRegister.Do(func() { sql.Register(cooldownStubDriverName, cooldownStubDriver{}) })
	key := fmt.Sprintf("case-%d", cooldownStubSequence.Add(1))
	script := &cooldownStubScript{rows: rows}
	cooldownStubScripts.Store(key, script)
	t.Cleanup(func() { cooldownStubScripts.Delete(key) })

	raw, err := sql.Open(cooldownStubDriverName, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	gdb, err := gorm.Open(ormmysql.New(ormmysql.Config{
		Conn:                      raw,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewRepository(gdb), script
}

func TestLastQueryAtForAccountExcludesCurrentQuery(t *testing.T) {
	repo, script := newCooldownTestRepository(t)

	got, err := repo.LastQueryAtForAccount(context.Background(), 41, 9001)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsZero() {
		t.Fatalf("only the current query should produce zero cooldown time, got %v", got)
	}

	script.mu.Lock()
	query := script.query
	args := append([]driver.NamedValue(nil), script.args...)
	script.mu.Unlock()
	if !strings.Contains(query, "account_id = ? AND id <> ?") {
		t.Fatalf("current query exclusion missing from SQL: %s", query)
	}
	// GORM 会在两个业务条件后再绑定 First 的 LIMIT 参数；这里只校验业务参数。
	if len(args) < 2 || args[0].Value != int64(41) || args[1].Value != int64(9001) {
		t.Fatalf("unexpected cooldown query arguments: %#v", args)
	}
}

func TestLastQueryAtForAccountKeepsOtherQueriesInCooldown(t *testing.T) {
	createdAt := time.Date(2026, time.September, 25, 10, 0, 0, 0, time.Local)
	startedAt := createdAt.Add(5 * time.Second)
	completedAt := createdAt.Add(20 * time.Second)
	tests := []struct {
		name string
		row  []driver.Value
		want time.Time
	}{
		{
			name: "pending query uses creation time",
			row:  []driver.Value{int64(9002), int64(41), QueryStatusPending, nil, nil, createdAt},
			want: createdAt,
		},
		{
			name: "running query uses start time",
			row:  []driver.Value{int64(9002), int64(41), QueryStatusRunning, startedAt, nil, createdAt},
			want: startedAt,
		},
		{
			name: "settled query uses completion time",
			row:  []driver.Value{int64(9002), int64(41), QueryStatusDone, startedAt, completedAt, createdAt},
			want: completedAt,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, _ := newCooldownTestRepository(t, tt.row)
			got, err := repo.LastQueryAtForAccount(context.Background(), 41, 9001)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(tt.want) {
				t.Fatalf("cooldown time = %v, want %v", got, tt.want)
			}
		})
	}
}
