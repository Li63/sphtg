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
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
	"github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// metricAccountRouteCmd is deliberately an offline operation. The dry-run
// writes a content-hashed manifest; apply validates the existing login on the
// destination egress before changing any pending query's route.
func metricAccountRouteCmd() *cobra.Command {
	var configPath, manifestPath, backupPath, backupHash, confirmHash, operatorName string
	var accountID, targetProxyID int64
	var apply, schedulerStopped, engineExited bool
	cmd := &cobra.Command{
		Use:   "metric-account-route",
		Short: "核验并迁移平台托管 AI 账号的固定代理出口",
		RunE: func(_ *cobra.Command, _ []string) error {
			if accountID <= 0 || targetProxyID <= 0 || manifestPath == "" {
				return errors.New("--account, --target-proxy and --manifest are required")
			}
			if _, err := os.Stat(configPath); err != nil {
				return err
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
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			if !apply {
				m, err := maintenance.BuildAccountRouteManifest(ctx, gdb, accountID, targetProxyID)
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
				fmt.Printf("route dry-run: account #%d proxy #%d -> #%d, pending %d, sha256 %s\n",
					m.AccountID, m.SourceProxyID, m.TargetProxyID, m.PendingQueries, m.SHA256)
				return nil
			}
			if !schedulerStopped || !engineExited {
				return errors.New("stop all metric schedulers and browser workers before apply")
			}
			if err := verifyBackup(backupPath, backupHash); err != nil {
				return err
			}
			data, err := os.ReadFile(manifestPath)
			if err != nil {
				return err
			}
			var m maintenance.AccountRouteManifest
			if err := json.Unmarshal(data, &m); err != nil {
				return err
			}
			if m.AccountID != accountID || m.TargetProxyID != targetProxyID {
				return errors.New("account or target proxy differs from manifest")
			}
			cipher, err := crypto.New(cfg.Crypto.MasterKey)
			if err != nil {
				return err
			}
			accounts := platformaccount.NewService(gdb, cipher)
			proxies := proxy.NewService(gdb, cipher)
			factory := prober.NewFactory(rule.NewService(gdb))
			cacheDir, err := cfg.StoragePath("chromium")
			if err != nil {
				return err
			}
			validate := func(ctx context.Context, accountID, proxyID int64) error {
				acc, bundle, err := accounts.GetWithCookies(m.TenantID, accountID)
				if err != nil || acc == nil || bundle == nil {
					return fmt.Errorf("account credential unavailable: %w", err)
				}
				if acc.CredentialVersion != m.CredentialVersion || acc.PlatformCode != m.PlatformCode {
					return maintenance.ErrManifestDrift
				}
				url, err := proxies.ResolveURL(proxyID)
				if err != nil {
					return err
				}
				p, err := factory.Get(ctx, acc.PlatformCode)
				if err != nil {
					return err
				}
				mgr := browser.New(browser.Options{Headless: true,
					Installer: browser.NewInstaller(browser.InstallOptions{CacheDir: cacheDir})})
				checkCtx, stop := context.WithTimeout(ctx, 60*time.Second)
				report, checkErr := p.CheckHealth(checkCtx, mgr, &platform.Account{
					ID: acc.ID, TenantID: acc.TenantID, PlatformCode: acc.PlatformCode,
					AccountName: acc.AccountName, LoginName: acc.LoginName, Cookies: *bundle,
				}, url)
				stop()
				closeErr := mgr.Close()
				if closeErr != nil {
					return fmt.Errorf("browser cleanup unconfirmed: %w", closeErr)
				}
				if checkErr != nil {
					return checkErr
				}
				if report.Status != "healthy" {
					return fmt.Errorf("login check status %s", report.Status)
				}
				return nil
			}
			if err := maintenance.ApplyAccountRouteMigration(ctx, gdb, &m, confirmHash,
				backupHash, operatorName, validate); err != nil {
				return err
			}
			fmt.Printf("account #%d route moved from proxy #%d to #%d; pending queries realigned\n",
				m.AccountID, m.SourceProxyID, m.TargetProxyID)
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/config.yaml", "server configuration")
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "new dry-run output / approved apply input")
	cmd.Flags().Int64Var(&accountID, "account", 0, "platform-managed account ID")
	cmd.Flags().Int64Var(&targetProxyID, "target-proxy", 0, "healthy destination proxy ID")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply after target login check")
	cmd.Flags().StringVar(&confirmHash, "confirm-sha256", "", "exact dry-run manifest hash")
	cmd.Flags().StringVar(&backupPath, "backup", "", "existing nonempty database backup")
	cmd.Flags().StringVar(&backupHash, "backup-sha256", "", "verified backup SHA-256")
	cmd.Flags().StringVar(&operatorName, "operator", "", "administrator identity for audit")
	cmd.Flags().BoolVar(&schedulerStopped, "scheduler-stopped", false, "assert all metric schedulers stopped")
	cmd.Flags().BoolVar(&engineExited, "engine-exited", false, "assert browser workers exited")
	return cmd
}
