// tempdb.go 为安装向导提供一次性 MySQL 连接，不依赖 gorm。
//
// 设计：
//   - 安装阶段配置尚未确定，复用 infra/db.Open 不合适（它需要 config.Config）
//   - 这里直接用 database/sql 拨号，3 秒超时
//   - 同时探测服务器版本号 → 用于兼容性提示
package install

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

type dbCaps struct {
	Version   string
	Major     int
	Minor     int
	Patch     int
	IsMariaDB bool
}

type tempDB struct {
	Raw  *sql.DB
	Caps dbCaps
}

func (t *tempDB) Close() error {
	if t.Raw == nil {
		return nil
	}
	return t.Raw.Close()
}

// buildDSN 构造 MySQL DSN。
//
// 关键参数:
//   - multiStatements=true: golang-migrate 必需。一个 .up.sql 含多条 CREATE TABLE,
//     mysql driver 默认拒绝多语句执行,migrate 会在第二条语句处报 Error 1064。
//   - charset=utf8mb4 + parseTime + loc=Local: 与 gorm Open 保持一致。
func buildDSN(host string, port int, user, password, database string) string {
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&collation=utf8mb4_unicode_ci&parseTime=true&loc=Local&multiStatements=true&timeout=3s&readTimeout=5s&writeTimeout=5s",
		user, password, host, port, database)
}

// openTempDB 拨号 + 探测版本。
func openTempDB(host string, port int, user, password, database string) (*tempDB, error) {
	if host == "" || port <= 0 || user == "" || database == "" {
		return nil, errors.New("host/port/user/database required")
	}
	d, err := sql.Open("mysql", buildDSN(host, port, user, password, database))
	if err != nil {
		return nil, err
	}
	d.SetConnMaxLifetime(time.Minute)
	d.SetMaxOpenConns(2)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.PingContext(ctx); err != nil {
		_ = d.Close()
		return nil, err
	}
	caps, err := probeCaps(ctx, d)
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	return &tempDB{Raw: d, Caps: caps}, nil
}

// probeCaps 读 `SELECT VERSION()` 并解析。MariaDB 通常会在 version 串里含 "MariaDB"。
func probeCaps(ctx context.Context, d *sql.DB) (dbCaps, error) {
	var v string
	if err := d.QueryRowContext(ctx, "SELECT VERSION()").Scan(&v); err != nil {
		return dbCaps{}, err
	}
	caps := dbCaps{
		Version:   v,
		IsMariaDB: strings.Contains(strings.ToLower(v), "mariadb"),
	}
	// 简单解析 N.M.P 前缀
	parts := strings.SplitN(v, "-", 2)
	nums := strings.Split(parts[0], ".")
	if len(nums) > 0 {
		caps.Major = atoiSafe(nums[0])
	}
	if len(nums) > 1 {
		caps.Minor = atoiSafe(nums[1])
	}
	if len(nums) > 2 {
		caps.Patch = atoiSafe(nums[2])
	}
	return caps, nil
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}
