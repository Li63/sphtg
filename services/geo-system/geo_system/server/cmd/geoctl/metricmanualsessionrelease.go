package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/metric/maintenance"
	"github.com/yuanxujie/geo-system/internal/infra/db"
)

// metricManualSessionReleaseCmd never infers process exit from session age.
func metricManualSessionReleaseCmd() *cobra.Command {
	var configPath, manifestPath, expectedWorker string
	var confirmHash, backupPath, backupHash, operatorName, exitEvidence string
	var sessionID int64
	var apply, schedulerStopped, goExited, chromeExited, abortValidation bool
	cmd := &cobra.Command{
		Use:   "metric-manual-session-release",
		Short: "人工核对旧浏览器退出后释放卡住的测评平台窗口",
		Long: "默认只读生成单个手动窗口清单。执行前须停止监测调度、验证数据库备份，" +
			"并独立确认旧 Go 和 Chrome 进程已退出；不会重新派发询问。",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMetricManualSessionRelease(cmd, configPath, manifestPath, expectedWorker,
				confirmHash, backupPath, backupHash, operatorName, exitEvidence,
				sessionID, apply, schedulerStopped, goExited, chromeExited, abortValidation)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/config.yaml", "server config.yaml path")
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "new dry-run output / approved apply input path")
	cmd.Flags().Int64Var(&sessionID, "session", 0, "exact metric manual session ID")
	cmd.Flags().StringVar(&expectedWorker, "expected-worker", "", "exact nonempty worker_id")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply approved manual release")
	cmd.Flags().StringVar(&confirmHash, "confirm-sha256", "", "exact SHA-256 printed by dry-run")
	cmd.Flags().StringVar(&backupPath, "backup", "", "existing nonempty database backup")
	cmd.Flags().StringVar(&backupHash, "backup-sha256", "", "independently verified backup SHA-256")
	cmd.Flags().BoolVar(&schedulerStopped, "scheduler-stopped", false, "assert all metric schedulers stopped")
	cmd.Flags().BoolVar(&goExited, "go-exited", false, "assert exact old Go owner process exited")
	cmd.Flags().BoolVar(&chromeExited, "chrome-exited", false, "assert exact old Chrome process exited")
	cmd.Flags().BoolVar(&abortValidation, "abort-unconfirmed-validation", false, "explicitly cancel a stranded uncommitted save validation")
	cmd.Flags().StringVar(&operatorName, "operator", "", "administrator identity stored in audit")
	cmd.Flags().StringVar(&exitEvidence, "exit-evidence", "", "old Go/Chrome exit evidence; no secrets")
	return cmd
}

func runMetricManualSessionRelease(cmd *cobra.Command, configPath, manifestPath, expectedWorker,
	confirmHash, backupPath, backupHash, operatorName, exitEvidence string,
	sessionID int64, apply, schedulerStopped, goExited, chromeExited, abortValidation bool) error {
	if manifestPath == "" || sessionID <= 0 || expectedWorker == "" {
		return errors.New("--manifest, --session and --expected-worker are required")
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
		m, err := maintenance.BuildManualSessionReleaseManifestWithAbort(ctx, gdb, sessionID, expectedWorker, abortValidation)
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
		fmt.Printf("dry-run manifest: %s\nsha256: %s\nsession: %d final: %s\n",
			manifestPath, m.SHA256, m.Session.ID, manualReleasePreviewStatus(m.Session.ManualConfirm))
		return nil
	}
	return applyMetricManualSessionRelease(ctx, gdb, manifestPath, expectedWorker, confirmHash,
		backupPath, backupHash, operatorName, exitEvidence, sessionID,
		schedulerStopped, goExited, chromeExited, abortValidation)
}

func manualReleasePreviewStatus(confirmed int8) string {
	if confirmed == 1 {
		return "success"
	}
	return "cancelled"
}

func applyMetricManualSessionRelease(ctx context.Context, gdb *gorm.DB,
	manifestPath, expectedWorker, confirmHash, backupPath, backupHash,
	operatorName, exitEvidence string, sessionID int64,
	schedulerStopped, goExited, chromeExited, abortValidation bool) error {
	if !schedulerStopped || !goExited || !chromeExited {
		return errors.New("--scheduler-stopped, --go-exited and --chrome-exited require independent verification")
	}
	if err := verifyBackup(backupPath, backupHash); err != nil {
		return err
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var m maintenance.ManualSessionReleaseManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m.Session.ID != sessionID || m.Session.WorkerID != expectedWorker || m.AbortUnconfirmedValidation != abortValidation {
		return errors.New("session, worker or abort-validation flag differs from approved manifest")
	}
	result, err := maintenance.ApplyManualSessionRelease(ctx, gdb, &m, confirmHash,
		backupHash, operatorName, exitEvidence)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(out))
	return nil
}
