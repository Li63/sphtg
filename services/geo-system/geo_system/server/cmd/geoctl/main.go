// Package main · geoctl 运维 CLI。
//
// 子命令规划：
//
//	geoctl version              打印版本信息
//	geoctl convert-from-node    把本机独立节点就地升级为完整独立中心(保留企业/客户数据)
//	geoctl migrate up           跑迁移到最新（不启动服务）
//	geoctl migrate down N       回退 N 步     （阶段 B）
//	geoctl migrate status       查迁移版本    （阶段 B）
//	geoctl migrate force <V>    强制设版本    （阶段 B）
//	geoctl reset-password ...   重置密码      （阶段 D）
//	geoctl provider list/...    管理 LLM provider（阶段 D）
//
// 已落地:version、convert-from-node、migrate up;其余子命令在对应阶段补全。
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/yuanxujie/geo-system/internal/pkg/version"
)

func main() {
	root := &cobra.Command{
		Use:           "geoctl",
		Short:         "元序界 GEO 运维 CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.AddCommand(versionCmd())
	root.AddCommand(convertCmd())
	root.AddCommand(migrateCmd())
	root.AddCommand(metricQueueRepairCmd())
	root.AddCommand(metricLeaseReleaseCmd())
	root.AddCommand(metricManualSessionReleaseCmd())
	root.AddCommand(metricAccountRouteCmd())
	root.AddCommand(exportCookiesCmd())
	root.AddCommand(exportMetricRuleCmd())

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "打印版本信息",
		Run: func(_ *cobra.Command, _ []string) {
			v := version.Current()
			fmt.Printf("geoctl %s (tag=%s commit=%s built=%s)\n",
				v.Version, v.BuildTag, v.Commit, v.BuildTime)
		},
	}
}
