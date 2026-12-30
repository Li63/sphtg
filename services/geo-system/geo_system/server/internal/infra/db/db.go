// Package db 封装 gorm + golang-migrate。
//
// 设计：
//   - Open 用 gorm 打开 MySQL（含连接池配置 + ping 验证）
//   - 迁移文件通过 embed.FS 内嵌进 binary
//   - Migrate / Status / Force 暴露给安装向导 + geoctl
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/config"
)

// Open 用配置打开 MySQL。
func Open(cfg config.DatabaseConfig) (*gorm.DB, error) {
	if cfg.Driver != "mysql" {
		return nil, fmt.Errorf("unsupported db driver %q (only mysql)", cfg.Driver)
	}
	if cfg.DSN == "" {
		return nil, errors.New("database.dsn is empty")
	}
	gdb, err := gorm.Open(mysql.Open(cfg.DSN), &gorm.Config{
		Logger:                                   gormlogger.Default.LogMode(gormlogger.Warn),
		DisableForeignKeyConstraintWhenMigrating: true,
		PrepareStmt:                              true,
		NowFunc: func() time.Time {
			// 强制本地时区，与 dsn 的 loc=Local 一致。
			return time.Now().Local()
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return nil, err
	}
	if cfg.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	}
	if cfg.MaxIdleConns > 0 {
		sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime > 0 {
		sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping mysql: %w", err)
	}
	return gdb, nil
}

// Close 关闭底层 *sql.DB。
func Close(gdb *gorm.DB) error {
	if gdb == nil {
		return nil
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
