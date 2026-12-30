package expiry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	driver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	infradb "github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/pkg/wecombot"
)

// A private schema lets concurrent workers use real transactions and unique
// keys without touching an installed database. No network requests to WeCom.
func TestExpiryMySQL(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if dsn == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN for MySQL integration")
	}
	cfg, err := driver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	cfg.DBName = fmt.Sprintf("test_expiry_%d", time.Now().UnixNano())
	if _, err = admin.Exec("CREATE DATABASE " + cfg.DBName + " CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP DATABASE " + cfg.DBName)
	cfg.ParseTime = true
	cfg.MultiStatements = true
	cfg.Loc, err = time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Discard, PrepareStmt: true})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := infradb.RunMigrationsRaw(conn); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 2, 30, 0, 0, time.UTC)
	today := midnight(now)
	s := &Service{db: db, log: zap.NewNop(), wait: func(context.Context, time.Duration) error { return nil }}
	var mu sync.Mutex
	var sent []string
	s.send = func(_ context.Context, body string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, body)
		return nil
	}
	if err := s.Run(ctx, now); err != nil || len(sent) != 0 {
		t.Fatalf("empty list: %v %v", err, sent)
	}
	for name, exp := range map[string]time.Time{
		"第十天": today.AddDate(0, 0, 11).Add(-time.Second), "第十一天": today.AddDate(0, 0, 11),
		"今日": now.Add(time.Second), "过期": now.Add(-time.Second), "明日": today.AddDate(0, 0, 1),
		"代理客户": now.Add(time.Hour), "代理": now.Add(time.Hour), "停用": now.Add(time.Hour),
		"迁出": now.Add(time.Hour), "删除": now.Add(time.Hour), "永久": now.Add(time.Hour),
	} {
		exec("INSERT INTO organizations(name,description,service_expires_at) VALUES (?,'',FROM_UNIXTIME(?))", name, exp.Unix())
	}
	exec("UPDATE organizations SET parent_agent_id=9 WHERE name='代理客户'")
	exec("UPDATE organizations SET org_type='agent' WHERE name='代理'")
	exec("UPDATE organizations SET status=0 WHERE name='停用'")
	exec("UPDATE organizations SET migration_status='migrated' WHERE name='迁出'")
	exec("UPDATE organizations SET deleted_at=NOW() WHERE name='删除'")
	exec("UPDATE organizations SET service_expires_at=NULL WHERE name='永久'")
	rows, err := candidates(db, now)
	if err != nil || len(rows) != 3 || rows[0].Name != "今日" || rows[1].Name != "明日" || rows[2].Name != "第十天" {
		t.Fatalf("candidates: %+v %v", rows, err)
	}
	var workers sync.WaitGroup
	for i := 0; i < 5; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := s.Run(ctx, now); err != nil {
				t.Error(err)
			}
		}()
	}
	workers.Wait()
	if len(sent) != 1 || !strings.Contains(sent[0], "今日到期 1 家") {
		t.Fatalf("concurrent delivery: %v", sent)
	}
	exec("UPDATE organizations SET service_expires_at=FROM_UNIXTIME(?) WHERE name='第十天'", today.AddDate(1, 0, 0).Unix())
	if err := s.Run(ctx, now.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || strings.Contains(sent[1], "第十天") || !strings.Contains(sent[1], "第十一天") {
		t.Fatalf("renewal: %v", sent)
	}

	// Simulate a restart between parts, including an ambiguous pre-submit record.
	for i, status := range []string{"sent", "unknown", "pending", "pending", "pending", "pending"} {
		exec("INSERT INTO enterprise_expiry_reminders(reminder_day,part_no,content,status) VALUES ('2027-01-02',?,?,?)", i+1, fmt.Sprint(i+1), status)
	}
	var deliveries []string
	s.send = func(_ context.Context, body string) error {
		deliveries = append(deliveries, body)
		switch body {
		case "3":
			if len(deliveries) == 1 {
				return wecombot.Rejection(45009)
			}
		case "4":
			return errors.New("missing receipt")
		case "5":
			return wecombot.Rejection(93000)
		}
		return nil
	}
	resume := func() {
		t.Helper()
		if err := s.Resume(ctx, now.AddDate(0, 0, 2)); err != nil {
			t.Fatal(err)
		}
	}
	resume()
	if len(deliveries) > 0 {
		t.Fatal("recovery interrupted an active sender")
	}
	exec("UPDATE enterprise_expiry_reminders SET updated_at=NOW()-INTERVAL 5 MINUTE")
	resume()
	exec("UPDATE enterprise_expiry_reminders SET updated_at=NOW()-INTERVAL 5 MINUTE")
	resume()
	if strings.Join(deliveries, ",") != "3,3,4,5,6" {
		t.Fatalf("unexpected attempts %v", deliveries)
	}
	var result string
	err = db.Raw("SELECT GROUP_CONCAT(CONCAT(status,attempts,LENGTH(content)) ORDER BY part_no) FROM enterprise_expiry_reminders WHERE reminder_day='2027-01-02' AND part_no>2").Row().Scan(&result)
	if err != nil || result != "sent20,unknown10,failed10,sent10" {
		t.Fatalf("unexpected receipts %q: %v", result, err)
	}
	down, err := os.ReadFile("../../infra/db/migrations/0241_enterprise_expiry_reminders.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(down))
	if db.Migrator().HasTable(&part{}) {
		t.Fatal("down migration left table behind")
	}
}
