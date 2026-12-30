package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// exportCookiesCmd: 把本地已存自媒体账号的 cookie 解密导出成 app/devtest.py --cookies 期望的 JSON。
//
// 闭环调试:
//
//	geoctl export-cookies --config configs/config-py.yaml --account 12 > ck.json
//	docker cp ck.json geo-pybrowser-py:/tmp/ck.json
//	docker exec geo-pybrowser-py python -m app.devtest --platform toutiao --cookies /tmp/ck.json
//
// 纯只读:只读 platform_accounts 一行、用 config 的 master_key 解密,绝不写库。JSON 走 stdout,
// 进度/提示走 stderr,便于 `> ck.json` 重定向。
func exportCookiesCmd() *cobra.Command {
	var (
		configPath string
		accountID  int64
		out        string
	)
	cmd := &cobra.Command{
		Use:   "export-cookies",
		Short: "导出某自媒体账号的解密 cookie(devtest --cookies 格式)",
		Long: "从本地 DB 取指定自媒体账号(platform_accounts.id),用 config 的 master_key 解密其 cookie,\n" +
			"输出成 app/devtest.py --cookies 期望的 JSON(schemas.CookieBundle,camelCase httpOnly/localStorage)。\n" +
			"用于本地直调 publisher 调试:export-cookies > ck.json,再喂给 devtest。纯只读,不写库。",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runExportCookies(configPath, accountID, out)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/config.yaml", "config.yaml 路径(读 DSN 与 master_key)")
	cmd.Flags().Int64Var(&accountID, "account", 0, "自媒体账号 id(platform_accounts.id)")
	cmd.Flags().StringVar(&out, "out", "", "输出文件;留空=打印到 stdout")
	_ = cmd.MarkFlagRequired("account")
	return cmd
}

func runExportCookies(configPath string, accountID int64, out string) error {
	if accountID <= 0 {
		return fmt.Errorf("--account 必须是正整数")
	}
	if _, err := os.Stat(configPath); err != nil {
		return fmt.Errorf("找不到 config 文件 %q —— 用 --config 指向真实 config.yaml: %w", configPath, err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("加载 config 失败 (%s): %w", configPath, err)
	}
	if cfg.Crypto.MasterKey == "" {
		return fmt.Errorf("config 缺少 crypto.master_key,无法解密 cookie")
	}
	cipher, err := crypto.New(cfg.Crypto.MasterKey)
	if err != nil {
		return fmt.Errorf("初始化 cipher 失败(master_key 格式非法?): %w", err)
	}
	gdb, err := db.Open(cfg.Database)
	if err != nil {
		return fmt.Errorf("连接数据库失败: %w", err)
	}
	defer func() { _ = db.Close(gdb) }()

	// 直接按主键取(任意租户/公共池均可——这是超管调试 CLI,不做租户隔离)。
	var a platformaccount.Account
	if err := gdb.First(&a, accountID).Error; err != nil {
		return fmt.Errorf("找不到自媒体账号 id=%d: %w", accountID, err)
	}
	cb, err := platformaccount.NewService(gdb, cipher).DecodeCredentialBundle(&a)
	if err != nil {
		return fmt.Errorf("解密 cookie 失败(config 的 master_key 与建库不一致?): %w", err)
	}

	buf, err := json.MarshalIndent(toPyCookieBundle(*cb), "", "  ")
	if err != nil {
		return err
	}
	if out == "" {
		fmt.Println(string(buf))
	} else if err := os.WriteFile(out, buf, 0o600); err != nil {
		return fmt.Errorf("写文件失败: %w", err)
	}

	dest := "(stdout)"
	if out != "" {
		dest = "→ " + out
	}
	fmt.Fprintf(os.Stderr, "✓ 账号 #%d 平台=%s 名称=%q cookies=%d %s\n",
		a.ID, a.PlatformCode, a.AccountName, len(cb.Cookies), dest)
	return nil
}

// toPyCookieBundle 把 platform.CookieBundle 转成 pybrowser.CookieBundle(camelCase 对齐 Python
// schemas.CookieBundle;逻辑同 selfmedia.toCookieBundle,这里独立复制以免 geoctl 依赖 selfmedia 内部)。
func toPyCookieBundle(b platform.CookieBundle) pybrowser.CookieBundle {
	out := pybrowser.CookieBundle{
		SchemaVersion:  b.SchemaVersion,
		Domain:         b.Domain,
		PrimaryOrigin:  b.PrimaryOrigin,
		Extra:          b.Extra,
		LocalStorage:   b.LocalStorage,
		SessionStorage: b.SessionStorage,
		BrowserVersion: b.BrowserVersion,
		RuleVersion:    b.RuleVersion,
	}
	if !b.ExpiresAt.IsZero() {
		out.ExpiresAt = b.ExpiresAt.Format(time.RFC3339)
	}
	for _, c := range b.Cookies {
		out.Cookies = append(out.Cookies, pybrowser.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Secure:   c.Secure,
			HttpOnly: c.HttpOnly,
			Expires: c.Expires,
			SameSite: c.SameSite,
			PartitionKey: c.PartitionKey,
		})
	}
	if !b.CapturedAt.IsZero() {
		out.CapturedAt = b.CapturedAt.UTC().Format(time.RFC3339)
	}
	for _, origin := range b.Origins {
		out.Origins = append(out.Origins, pybrowser.OriginStorage{Origin: origin.Origin,
			LocalStorage: origin.LocalStorage, SessionStorage: origin.SessionStorage})
	}
	return out
}
