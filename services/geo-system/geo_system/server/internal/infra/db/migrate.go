// migrate.go 包装 golang-migrate 的常用操作。
package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"

	"github.com/golang-migrate/migrate/v4"
	mysqldrv "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"gorm.io/gorm"
)

const migrationsRoot = "migrations"

// MigrationsSubpath 是迁移目录相对 server 模块根目录的位置(与 embed.go 的 //go:embed migrations 对应)。
// 「中心现编现打 node 发布包」据此定位将被 go:embed 打进二进制的那份迁移集。
const MigrationsSubpath = "internal/infra/db/migrations"

// ValidateSourceMigrations 校验磁盘上 server 模块根目录(sourceDir)下、
// 将被 go:embed 打进二进制的迁移集没有撞号 / 命名不规范。
//
// 供「中心现编现打 node 发布包」在 go build 前 fail-fast:用 golang-migrate 自家的 iofs 解析器
// 预演一遍 —— 同一 version+direction 出现两次(典型:tar 解压新包覆盖旧 source/ 时残留的孤儿迁移,
// 如改名前的 0062_rename_*)会在这里直接报错,把问题暴露在「打包时」而非「客户装机时」。
func ValidateSourceMigrations(sourceDir string) error {
	src, err := iofs.New(os.DirFS(sourceDir), MigrationsSubpath)
	if err != nil {
		return err
	}
	return src.Close()
}

func newMigrateFromSQLDB(sqlDB *sql.DB) (*migrate.Migrate, error) {
	src, err := iofs.New(migrationsFS, migrationsRoot)
	if err != nil {
		return nil, fmt.Errorf("iofs source: %w", err)
	}
	drv, err := mysqldrv.WithInstance(sqlDB, &mysqldrv.Config{})
	if err != nil {
		return nil, fmt.Errorf("mysql driver: %w", err)
	}
	return migrate.NewWithInstance("iofs", src, "mysql", drv)
}

func newMigrate(gdb *gorm.DB) (*migrate.Migrate, error) {
	sqlDB, err := gdb.DB()
	if err != nil {
		return nil, err
	}
	return newMigrateFromSQLDB(sqlDB)
}

// AutoMigrate 启动期跑 pending migration（已装态用）。
func AutoMigrate(gdb *gorm.DB) error {
	m, err := newMigrate(gdb)
	if err != nil {
		return err
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}

// RunMigrationsRaw 用 *sql.DB 直接跑迁移（安装向导用，避免依赖 gorm）。
func RunMigrationsRaw(sqlDB *sql.DB) error {
	m, err := newMigrateFromSQLDB(sqlDB)
	if err != nil {
		return err
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}

// Status 当前版本 + dirty。
func Status(gdb *gorm.DB) (version uint, dirty bool, err error) {
	m, err := newMigrate(gdb)
	if err != nil {
		return 0, false, err
	}
	v, d, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return 0, false, nil
	}
	return v, d, err
}

// Down 回退 N 步（geoctl 用）。
func Down(gdb *gorm.DB, n int) error {
	m, err := newMigrate(gdb)
	if err != nil {
		return err
	}
	if err := m.Steps(-n); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}

// Force 强制设置版本，清 dirty 状态（geoctl 用）。
func Force(gdb *gorm.DB, ver int) error {
	m, err := newMigrate(gdb)
	if err != nil {
		return err
	}
	return m.Force(ver)
}
