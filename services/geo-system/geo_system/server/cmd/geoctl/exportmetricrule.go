package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/infra/db"
)

// exportMetricRuleCmd: 把一条测评平台规则(metric_rules 行)导出成 app/metric_devtest.py --rule 期望的 JSON。
//
// 闭环调试(测评 ask 路径):
//
//	geoctl export-metric-rule --config configs/config-py.yaml --platform doubao > rule.json
//	geoctl export-cookies     --config configs/config-py.yaml --account 1     > ck.json
//	docker cp rule.json geo-pybrowser-py:/tmp/rule.json
//	docker cp ck.json   geo-pybrowser-py:/tmp/ck.json
//	docker exec geo-pybrowser-py python -m app.metric_devtest --rule /tmp/rule.json --cookies /tmp/ck.json --question "..."
//
// 纯只读:只读 metric_rules 一行,绝不写库。导出的 JSON 即 pyEngine.Ask 下发 Python 的同一份规则
// DSL(json.Marshal(rule.Rule);rule.Rule 的 json tag 就是 Go↔Python 契约),Python parse_rule 直接解析。
// JSON 走 stdout,进度/提示走 stderr,便于 `> rule.json` 重定向。
func exportMetricRuleCmd() *cobra.Command {
	var (
		configPath string
		platform   string
		out        string
	)
	cmd := &cobra.Command{
		Use:   "export-metric-rule",
		Short: "导出某测评平台的规则 DSL(metric_devtest --rule 格式)",
		Long: "从本地 DB 取指定测评平台(metric_rules.platform_code)的规则,json.Marshal 成\n" +
			"app/metric_devtest.py --rule 期望的 DSL JSON(与 pyEngine 下发 Python 的规则逐字节一致)。\n" +
			"用于本地直调 RuleProber.ask 调试问答抽取/截图/分享链接。纯只读,不写库。",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runExportMetricRule(configPath, platform, out)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/config.yaml", "config.yaml 路径(读 DSN)")
	cmd.Flags().StringVar(&platform, "platform", "", "测评平台 code(metric_rules.platform_code),如 doubao/deepseek/kimi")
	cmd.Flags().StringVar(&out, "out", "", "输出文件;留空=打印到 stdout")
	_ = cmd.MarkFlagRequired("platform")
	return cmd
}

func runExportMetricRule(configPath, platform, out string) error {
	if platform == "" {
		return fmt.Errorf("--platform 必须给(metric_rules.platform_code)")
	}
	if _, err := os.Stat(configPath); err != nil {
		return fmt.Errorf("找不到 config 文件 %q —— 用 --config 指向真实 config.yaml: %w", configPath, err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("加载 config 失败 (%s): %w", configPath, err)
	}
	gdb, err := db.Open(cfg.Database)
	if err != nil {
		return fmt.Errorf("连接数据库失败: %w", err)
	}
	defer func() { _ = db.Close(gdb) }()

	r, err := rule.NewService(gdb).GetByCode(context.Background(), platform)
	if err != nil {
		return fmt.Errorf("找不到测评平台规则 platform_code=%q: %w", platform, err)
	}

	// json.Marshal(rule.Rule) 即 pyEngine.Ask 下发 Python 的同一份 DSL(内嵌 JS 原样保留),
	// Python parse_rule 据 json tag 解析成强类型 Rule。
	buf, err := json.MarshalIndent(r, "", "  ")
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
	fmt.Fprintf(os.Stderr, "✓ 规则 platform=%s 名称=%q enabled=%d home=%s %s\n",
		r.PlatformCode, r.PlatformName, r.Enabled, r.HomeURL, dest)
	return nil
}
