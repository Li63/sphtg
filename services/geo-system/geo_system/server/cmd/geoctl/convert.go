package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/convert"
	"github.com/yuanxujie/geo-system/internal/infra/db"
)

// convertCmd: 把本机已部署的独立节点(代理端)就地升级为完整独立中心。
//
// 同机原地的优势:直接从现有 config.yaml 读 master_key,免去最危险的「手动粘贴密钥」环节。
// 典型流程(geo-server 须先停机):
//
//	./stop.sh
//	# 用中心版 geo-server / geoctl 替换二进制
//	./geoctl convert-from-node            # 跑前向迁移 + 数据订正 + 改写 config 形态
//	./start.sh                            # 以中心形态启动
func convertCmd() *cobra.Command {
	var (
		configPath string
		assumeYes  bool
		dryRun     bool
		port       string
		force      bool
	)
	cmd := &cobra.Command{
		Use:   "convert-from-node",
		Short: "把本机已部署的独立节点升级为完整独立中心(保留企业/客户数据)",
		Long: "把一个已部署的独立节点(代理端)就地升级为完整独立中心:\n" +
			"  - 从 --config 读取 DSN 与 master_key(免粘贴),试解密校验密钥正确性\n" +
			"  - 跑前向迁移补 schema\n" +
			"  - 企业 parent_agent_id 归 0(转超管直属)、清迁出标记、删本机解不开的系统模板\n" +
			"  - 改写 config:node.mode→central、清空 license_key\n" +
			"客户余额/算力/业务数据原样保留。请在 geo-server 停机、且已备份数据库后运行。",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runConvertFromNode(configPath, assumeYes, dryRun, force, port)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/config.yaml", "config.yaml 路径(读取 DSN 与 master_key)")
	cmd.Flags().BoolVar(&assumeYes, "yes", false, "跳过交互确认,直接执行")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "只探测并打印将要做的改动,不写库不改 config")
	cmd.Flags().StringVar(&port, "port", "", "转换后监听端口(如 :8200);留空=保持现有端口")
	cmd.Flags().BoolVar(&force, "force", false, "即便 config 当前不是 node 模式也强制执行(危险,慎用)")
	return cmd
}

func runConvertFromNode(configPath string, assumeYes, dryRun, force bool, port string) error {
	// 显式存在性检查:config.Load 对「文件不存在」会静默回落默认配置(空 master_key/无 node 段),
	// 会让人误以为「配置不是节点」。转换必须读到真实 config,故缺文件直接硬报错,指明该指向哪。
	if _, err := os.Stat(configPath); err != nil {
		return fmt.Errorf("找不到 config 文件 %q —— 请用 --config 指向节点真实的 config.yaml"+
			"(通常在节点部署目录,如 /www/wwwroot/geo-node/config.yaml): %w", configPath, err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("加载 config 失败 (%s): %w", configPath, err)
	}
	// 节点信号:显式 node.mode=node,或带 license_key。节点的「节点性」主要来自编译期 compiledMode=node,
	// config.mode 可能缺省被 normalize 默认成 central,故不能只认 mode(否则会把没显式写 mode 的合法节点挡掉)。
	// 真正的安全闸门是下面的 ProbeConvert(必须是既有已装库)与 master_key 试解密,这里只是「别指错配置」的软提示。
	mode := strings.TrimSpace(cfg.Node.Mode)
	hasLicense := strings.TrimSpace(cfg.Node.LicenseKey) != ""
	if mode != "node" && !hasLicense && !force {
		return fmt.Errorf("当前 config 看起来不是待升级的独立节点(node.mode=%q 且无 license_key);"+
			"若确认要转换请加 --force", mode)
	}
	if strings.TrimSpace(cfg.Crypto.MasterKey) == "" {
		return fmt.Errorf("config 缺少 crypto.master_key,无法继续(它是解开既有加密数据的唯一钥匙)")
	}

	gdb, err := db.Open(cfg.Database)
	if err != nil {
		return fmt.Errorf("连接数据库失败: %w", err)
	}
	defer func() { _ = db.Close(gdb) }()
	sqlDB, err := gdb.DB()
	if err != nil {
		return err
	}

	probe, err := convert.ProbeConvert(sqlDB)
	if err != nil {
		return fmt.Errorf("探测数据库失败: %w", err)
	}
	if !probe.ExistingInstall {
		return fmt.Errorf("目标库未检测到已安装的系统(setup_state.installed≠1),没有可升级的数据")
	}
	if probe.MigrationDirty {
		return fmt.Errorf("迁移处于 dirty 状态(version=%d),请先修复迁移再升级", probe.MigrationVersion)
	}

	// master_key 试解密校验:同机读的就是建库那把,正常必过;异常(粘错/库被换)立即拦截。
	ok, tested, verr := convert.ValidateMasterKey(sqlDB, cfg.Crypto.MasterKey)
	if verr != nil {
		return fmt.Errorf("master_key 格式非法: %w", verr)
	}
	switch {
	case tested && !ok:
		return fmt.Errorf("master_key 无法解开既有密文 —— config.yaml 的 crypto.master_key 与建库时不一致,已中止(绝不能用错误密钥继续)")
	case !tested:
		fmt.Println("⚠ 库内无可校验的本地密文样本,无法自动校验 master_key;将信任 config 中的值继续。请确认它与原节点完全一致。")
	default:
		fmt.Println("✓ master_key 校验通过(试解密既有本地密文成功)")
	}

	fmt.Println("\n── 升级计划:节点 → 独立中心 ──────────────────────────")
	fmt.Printf("  config           : %s\n", configPath)
	fmt.Printf("  当前迁移版本     : %d\n", probe.MigrationVersion)
	fmt.Printf("  企业(将转直属)   : %d 家  (当前归属代理 id: %v)\n", probe.EnterpriseCount, probe.AgentIDs)
	fmt.Printf("  系统模板(将清理) : %d 条 content_encrypted(本机解不开)\n", probe.EncryptedTemplates)
	fmt.Printf("  形态切换         : node.mode node → central;清空 license_key\n")
	if strings.TrimSpace(port) != "" {
		fmt.Printf("  监听端口         : %s\n", port)
	} else {
		fmt.Printf("  监听端口         : 保持现有 %s\n", cfg.Server.Addr)
	}
	fmt.Println("  将先跑前向迁移,再做上述数据订正(单事务)。客户余额/算力/业务数据原样保留。")
	fmt.Println("───────────────────────────────────────────────────────")

	if dryRun {
		fmt.Println("\n[dry-run] 仅探测,未做任何改动。")
		return nil
	}
	if !assumeYes && !confirmStdin("确认执行升级吗?此操作会改写数据库与 config(请确认已备份)。[y/N] ") {
		fmt.Println("已取消。")
		return nil
	}

	// 先做迁移 + 数据订正;成功后再落 config 形态,避免「config 已变中心、库订正失败」的中间态。
	rep, err := convert.ApplyConvert(sqlDB, convert.Options{
		AgentIDs:                 nil, // nil = 所有 parent_agent_id>0 的企业一律转直属(彻底独立)
		DeleteEncryptedTemplates: true,
		RunMigrations:            true,
	})
	if err != nil {
		return fmt.Errorf("数据订正失败(config 未改,可重试): %w", err)
	}

	cfg.Node.Mode = "central"
	cfg.Node.LicenseKey = ""
	if p := strings.TrimSpace(port); p != "" {
		cfg.Server.Addr = p
	}
	if err := config.Save(cfg, configPath); err != nil {
		return fmt.Errorf("数据已订正,但写 config 失败,请手动把 node.mode 改为 central 并清空 license_key: %w", err)
	}

	fmt.Println("\n✓ 升级完成。")
	fmt.Printf("  迁移已应用       : %v\n", rep.MigrationsApplied)
	fmt.Printf("  企业转直属       : %d 家\n", rep.EnterprisesReassigned)
	fmt.Printf("  清迁出标记       : %d 家\n", rep.MigrationFlagsCleared)
	fmt.Printf("  删系统模板       : %d 条\n", rep.TemplatesDeleted)
	fmt.Println("\n后续:")
	fmt.Println("  1) 确认已用『中心版 geo-server』替换二进制,然后启动 geo-server(将以中心形态运行)。")
	fmt.Println("  2) 登录超管后台,配置你自己的 LLM Provider 密钥与媒体供应商凭证(节点本地无真实密钥)。")
	fmt.Println("  3) 与原中心结清代理账户余额并吊销 license(由原中心侧操作)。")
	return nil
}

func confirmStdin(prompt string) bool {
	fmt.Print(prompt)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}
