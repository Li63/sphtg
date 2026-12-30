package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/metric/maintenance"
	"github.com/yuanxujie/geo-system/internal/infra/db"
)

// metricQueueRepairCmd never runs automatically or through a web API. Operators
// first stop metric scheduling, take a verified backup and inspect a dry-run
// manifest. Apply compares every task and query with that immutable manifest.
func metricQueueRepairCmd() *cobra.Command {
	var configPath, manifestPath, deleteCSV, resumeCSV, confirmHash, backupPath, backupHash string
	var accountID, blockerQueryID int64
	var apply, schedulerStopped bool
	cmd := &cobra.Command{
		Use:   "metric-queue-repair",
		Short: "审计并修复一次性测评账号阻塞队列",
		Long: "默认只读生成清单；--apply 必须提供清单哈希、非空备份文件和调度已停止确认。" +
			"只执行原本 pending 的询问，不改财务流水、不退款。",
		RunE: func(_ *cobra.Command, _ []string) error {
			if manifestPath == "" {
				return errors.New("--manifest is required")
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
			if !apply {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				deletes, err := parseTaskIDs(deleteCSV)
				if err != nil {
					return fmt.Errorf("--delete: %w", err)
				}
				resumes, err := parseTaskIDs(resumeCSV)
				if err != nil {
					return fmt.Errorf("--resume: %w", err)
				}
				m, err := maintenance.BuildManifest(ctx, gdb, accountID, blockerQueryID, deletes, resumes)
				if err != nil {
					return err
				}
				data, err := json.MarshalIndent(m, "", "  ")
				if err != nil {
					return err
				}
				data = append(data, '\n')
				if err := writeNewManifest(manifestPath, data); err != nil {
					return err
				}
				fmt.Printf("dry-run manifest: %s\nsha256: %s\ndelete: %d, resume: %d\n", manifestPath, m.SHA256, len(m.Delete), len(m.Resume))
				return nil
			}
			if !schedulerStopped {
				return errors.New("--scheduler-stopped must be set only after all metric schedulers are stopped")
			}
			if err := verifyBackup(backupPath, backupHash); err != nil {
				return err
			}
			data, err := os.ReadFile(manifestPath)
			if err != nil {
				return err
			}
			var m maintenance.Manifest
			if err := json.Unmarshal(data, &m); err != nil {
				return err
			}
			shotRoot, err := filepath.Abs(filepath.Join(cfg.Storage.Root, "metric-screenshots"))
			if err != nil {
				return err
			}
			if info, err := os.Stat(shotRoot); err != nil {
				return fmt.Errorf("metric screenshot root is unavailable: %w", err)
			} else if !info.IsDir() {
				return errors.New("metric screenshot root is not a directory")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			result, err := maintenance.Apply(ctx, gdb, &m, confirmHash, shotRoot)
			if err != nil {
				return err
			}
			out, err := json.MarshalIndent(result, "", "  ")
			if err != nil {
				return err
			}
			fmt.Println(string(out))
			if len(result.ScreenshotCleanupErr) > 0 {
				return errors.New("database repair committed; screenshot cleanup incomplete, rerun same manifest")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/config.yaml", "server config.yaml path")
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "dry-run output / apply input manifest path")
	cmd.Flags().Int64Var(&accountID, "account", 0, "blocked platform account id for dry-run")
	cmd.Flags().Int64Var(&blockerQueryID, "blocker-query", 0, "stale running query id for dry-run")
	cmd.Flags().StringVar(&deleteCSV, "delete", "", "comma-separated older task IDs for physical purge")
	cmd.Flags().StringVar(&resumeCSV, "resume", "", "comma-separated latest task IDs to resume")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the approved manifest")
	cmd.Flags().StringVar(&confirmHash, "confirm-sha256", "", "exact SHA-256 printed by dry-run")
	cmd.Flags().StringVar(&backupPath, "backup", "", "path to existing nonempty database backup")
	cmd.Flags().StringVar(&backupHash, "backup-sha256", "", "independently verified SHA-256 of the database backup")
	cmd.Flags().BoolVar(&schedulerStopped, "scheduler-stopped", false, "assert all metric schedulers have been stopped")
	return cmd
}

func parseTaskIDs(csv string) ([]int64, error) {
	if strings.TrimSpace(csv) == "" {
		return nil, errors.New("task IDs are required")
	}
	parts := strings.Split(csv, ",")
	ids := make([]int64, 0, len(parts))
	seen := map[int64]bool{}
	for _, part := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate task ID %q", part)
		}
		ids = append(ids, id)
		seen[id] = true
	}
	return ids, nil
}

func writeNewManifest(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

func requireNonemptyBackup(path string) error {
	if path == "" {
		return errors.New("--backup is required for --apply")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("backup must be an existing nonempty regular file")
	}
	return nil
}

func verifyBackup(path, expectedHash string) error {
	if err := requireNonemptyBackup(path); err != nil {
		return err
	}
	if len(expectedHash) != 64 {
		return errors.New("--backup-sha256 must be a 64-character SHA-256 digest")
	}
	want, err := hex.DecodeString(expectedHash)
	if err != nil {
		return fmt.Errorf("invalid --backup-sha256: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := h.Sum(nil); !equalHash(got, want) {
		return errors.New("database backup SHA-256 mismatch")
	}
	return nil
}

func equalHash(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
