package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/infra/db"
)

// migrateCmd applies embedded migrations without starting the application or
// its scheduler. Maintenance procedures use this while geo-server is stopped.
func migrateCmd() *cobra.Command {
	var configPath string
	cmd := &cobra.Command{Use: "migrate", Short: "独立执行数据库迁移"}
	up := &cobra.Command{
		Use:   "up",
		Short: "迁移数据库到此二进制内置的最新版本（不启动调度器）",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if _, err := os.Stat(configPath); err != nil {
				return fmt.Errorf("找不到配置文件 %q: %w", configPath, err)
			}
			cfg, err := config.Load(configPath)
			if err != nil {
				return fmt.Errorf("读取配置文件: %w", err)
			}
			gdb, err := db.Open(cfg.Database)
			if err != nil {
				return err
			}
			defer func() { _ = db.Close(gdb) }()
			before, dirty, err := db.Status(gdb)
			if err != nil {
				return fmt.Errorf("读取迁移版本: %w", err)
			}
			if dirty {
				return fmt.Errorf("数据库迁移处于 dirty 状态(version=%d)，请先修复", before)
			}
			if err := db.AutoMigrate(gdb); err != nil {
				return err
			}
			after, dirty, err := db.Status(gdb)
			if err != nil {
				return fmt.Errorf("核对迁移版本: %w", err)
			}
			if dirty {
				return fmt.Errorf("迁移后数据库处于 dirty 状态(version=%d)", after)
			}
			fmt.Printf("数据库迁移版本: %d → %d\n", before, after)
			return nil
		},
	}
	up.Flags().StringVar(&configPath, "config", "configs/config.yaml", "config.yaml 路径")
	cmd.AddCommand(up)
	return cmd
}
