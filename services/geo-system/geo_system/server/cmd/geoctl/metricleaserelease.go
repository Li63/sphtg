package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/metric/maintenance"
	"github.com/yuanxujie/geo-system/internal/infra/db"
)

// metricLeaseReleaseCmd is an exceptional, human-gated operation. Neither a
// missed heartbeat nor a process restart is enough to invoke it automatically.
func metricLeaseReleaseCmd() *cobra.Command {
	var configPath, manifestPath, expectedOwner, expectedInstance string
	var confirmHash, backupPath, backupHash, operatorName, exitEvidence string
	var queryID int64
	var apply, schedulerStopped, engineExited bool
	cmd := &cobra.Command{
		Use:   "metric-lease-release",
		Short: "人工封存残留询问并释放已退出执行器的账号租约",
		Long: "默认只读生成单条询问的租约清单。执行前须停止所有监测调度器、验证数据库备份，" +
			"并由管理员确认旧 Go/PyBrowser 执行器已退出。运行中的询问只封存为失败/结果不明，绝不重发。",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if manifestPath == "" || queryID <= 0 || expectedOwner == "" ||
				!cmd.Flags().Changed("expected-instance") {
				return errors.New("--manifest, --query, --expected-owner and explicit --expected-instance are required")
			}
			if _, err := os.Stat(configPath); err != nil {
				return fmt.Errorf("config file is required: %w", err)
			}
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			gdb, err := db.Open(cfg.Database)
			if err != nil {
				return err
			}
			defer func() { _ = db.Close(gdb) }()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if !apply {
				m, err := maintenance.BuildLeaseReleaseManifest(ctx, gdb, queryID, expectedOwner, expectedInstance)
				if err != nil {
					return err
				}
				data, err := json.MarshalIndent(m, "", "  ")
				if err != nil {
					return err
				}
				if err := writeNewManifest(manifestPath, append(data, '\n')); err != nil {
					return err
				}
				fmt.Printf("dry-run manifest: %s\nsha256: %s\nquery: %d status: %s\n", manifestPath, m.SHA256, m.Query.ID, m.Query.Status)
				return nil
			}
			if !schedulerStopped || !engineExited {
				return errors.New("--scheduler-stopped and --engine-exited must be set after manual verification")
			}
			if err := verifyBackup(backupPath, backupHash); err != nil {
				return err
			}
			data, err := os.ReadFile(manifestPath)
			if err != nil {
				return err
			}
			var m maintenance.LeaseReleaseManifest
			if err := json.Unmarshal(data, &m); err != nil {
				return err
			}
			if m.Query.ID != queryID || m.Query.DispatchOwner != expectedOwner || m.Query.DispatchInstanceID != expectedInstance {
				return errors.New("query, owner or instance flags differ from approved manifest")
			}
			result, err := maintenance.ApplyLeaseRelease(ctx, gdb, &m, confirmHash, backupHash, operatorName, exitEvidence)
			if err != nil {
				return err
			}
			out, err := json.MarshalIndent(result, "", "  ")
			if err != nil {
				return err
			}
			fmt.Println(string(out))
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/config.yaml", "server config.yaml path")
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "new dry-run output / approved apply input path")
	cmd.Flags().Int64Var(&queryID, "query", 0, "exact metric query ID")
	cmd.Flags().StringVar(&expectedOwner, "expected-owner", "", "exact nonempty dispatch_owner")
	cmd.Flags().StringVar(&expectedInstance, "expected-instance", "", "exact dispatch_instance_id; specify even when empty")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the approved manual release")
	cmd.Flags().StringVar(&confirmHash, "confirm-sha256", "", "exact SHA-256 printed by dry-run")
	cmd.Flags().StringVar(&backupPath, "backup", "", "existing nonempty database backup")
	cmd.Flags().StringVar(&backupHash, "backup-sha256", "", "independently verified SHA-256 of backup")
	cmd.Flags().BoolVar(&schedulerStopped, "scheduler-stopped", false, "assert all metric schedulers have been stopped")
	cmd.Flags().BoolVar(&engineExited, "engine-exited", false, "assert the exact old Go/PyBrowser executor has exited")
	cmd.Flags().StringVar(&operatorName, "operator", "", "administrator identity stored in audit")
	cmd.Flags().StringVar(&exitEvidence, "exit-evidence", "", "process exit verification details; no secrets")
	return cmd
}
