// Package install 实现安装向导后端逻辑。
//
// API 接口(详见 handler.go):
//
//	GET  /api/v1/install/status      当前安装状态
//	POST /api/v1/install/db/test     测试 MySQL 连接 + 兼容性提示
//	POST /api/v1/install/redis/test  测试 Redis 连接
//	POST /api/v1/install/run         执行完整安装(连 DB → 迁移 → 写 config → 创建超管 → 写 lock)
//
// 已装态判定:configs/install.lock 存在即视为已装。
package install

import (
	"context"
	stdrand "crypto/rand"
	"database/sql"
	stdhex "encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/convert"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/version"
)

// Service 持有安装期所需的依赖与回调。
type Service struct {
	cfg        *config.Config
	configPath string

	// OnComplete 安装成功后由 handler 异步触发(go svc.TriggerComplete())。
	// main 通过这个回调把 HTTP server shutdown + selfRestart。
	OnComplete func()
}

func New(cfg *config.Config, configPath string) *Service {
	return &Service{cfg: cfg, configPath: configPath}
}

// Status 返回安装状态概览(给前端引导页展示)。
func (s *Service) Status() StatusResp {
	cur := version.Current()
	abs, _ := filepath.Abs(InstallLockFile)
	configAbs, _ := filepath.Abs(s.configPath)
	return StatusResp{
		Installed:   s.Installed(),
		Version:     cur.Version,
		BuildTag:    cur.BuildTag,
		ServerMode:  s.cfg.Server.Mode,
		GoVersion:   runtime.Version(),
		WriteableOK: checkWriteable("configs", "storage"),
		ConfigPath:  configAbs,
		LockPath:    abs,
		IsNode:      node.IsNode(),
	}
}

// Installed 判断 install.lock 是否存在。
func (s *Service) Installed() bool {
	abs, _ := filepath.Abs(InstallLockFile)
	info, err := os.Stat(abs)
	return err == nil && !info.IsDir()
}

// TestDB 连一次 MySQL,返回版本号与兼容性结论。
func (s *Service) TestDB(_ context.Context, req DBTestReq) (DBTestResp, error) {
	d, err := openTempDB(req.Host, req.Port, req.User, req.Password, req.Database)
	if err != nil {
		return DBTestResp{}, fmt.Errorf("connect mysql: %w", err)
	}
	defer d.Close()
	resp := DBTestResp{OK: true, Version: d.Caps.Version}
	switch {
	case d.Caps.IsMariaDB:
		resp.Compatibility = "warning"
		resp.Note = "MariaDB 检测到。本系统未做 MariaDB 兼容测试,建议改用 MySQL 8.0+。"
	case d.Caps.Major >= 8:
		resp.Compatibility = "best"
		resp.Note = "MySQL 8.0+,全部特性可用。"
	case d.Caps.Major == 5 && d.Caps.Minor >= 7:
		resp.Compatibility = "good"
		resp.Note = "MySQL 5.7,主要功能可用。"
	default:
		resp.Compatibility = "warning"
		resp.Note = "MySQL 版本过低或未识别:" + d.Caps.Version + ",建议升级到 5.7+。"
	}
	return resp, nil
}

// TestRedis 连一次 Redis,返回版本号。
func (s *Service) TestRedis(ctx context.Context, req RedisTestReq) (RedisTestResp, error) {
	c := redis.NewClient(&redis.Options{Addr: req.Addr, Password: req.Password, DB: req.DB})
	defer func() { _ = c.Close() }()

	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx).Err(); err != nil {
		return RedisTestResp{}, fmt.Errorf("ping redis: %w", err)
	}
	infoCtx, cancel2 := context.WithTimeout(ctx, 3*time.Second)
	defer cancel2()
	info, _ := c.Info(infoCtx, "server").Result()
	return RedisTestResp{OK: true, Version: extractRedisVersion(info)}, nil
}

// Run 执行完整安装流程。任一子步骤失败都返回错误,不写 lock。
func (s *Service) Run(ctx context.Context, req RunReq) (RunResp, error) {
	if s.Installed() {
		return RunResp{}, errors.New("already installed")
	}
	resp := RunResp{Steps: []string{}}

	// (1) DB 连接 + 探测版本
	main, err := openTempDB(req.Database.Host, req.Database.Port,
		req.Database.User, req.Database.Password, req.Database.Database)
	if err != nil {
		return resp, fmt.Errorf("connect db: %w", err)
	}
	defer main.Close()
	resp.Steps = append(resp.Steps, "database connected: "+main.Caps.Version)

	// (2) Redis 连接
	if _, err := s.TestRedis(ctx, req.Redis); err != nil {
		return resp, err
	}
	resp.Steps = append(resp.Steps, "redis ok")

	// (3) 跑迁移(独立短连接,避免影响主连接的事务状态)
	migDB, err := openTempDB(req.Database.Host, req.Database.Port,
		req.Database.User, req.Database.Password, req.Database.Database)
	if err != nil {
		return resp, fmt.Errorf("open migrator db: %w", err)
	}
	if err := db.RunMigrationsRaw(migDB.Raw); err != nil {
		_ = migDB.Close()
		return resp, fmt.Errorf("migrate: %w", err)
	}
	_ = migDB.Close()
	resp.Steps = append(resp.Steps, "migrations applied")

	// (4) 生成 secret + master_key + tls_cron_token(先于 admin 创建,但写 config 要用)
	//     三者均为机密,一律随机生成、绝不让用户输入:
	//       jwtSecret    会话签名密钥(可泄露=伪造 token)
	//       masterKey    AES-256-GCM 主密钥(加密 provider key / 平台账号 cookie,装后不可变)
	//       tlsCronToken /api/v1/public/tls-pending 令牌(自动签 cron 用);随机生成 → 自动签开箱即用,免手填
	jwtSecret, err := genHex(48)
	if err != nil {
		return resp, fmt.Errorf("gen jwt secret: %w", err)
	}
	masterKey, err := crypto.GenerateMasterKey()
	if err != nil {
		return resp, fmt.Errorf("gen master_key: %w", err)
	}
	tlsCronToken, err := genHex(24)
	if err != nil {
		return resp, fmt.Errorf("gen tls_cron_token: %w", err)
	}

	// (5) 在一个事务里:创建超管 + 标记 setup_state.installed=1
	// 否则一旦 5 成功 6 失败,user 已写入但状态未标记,重跑安装会因 username 冲突卡住。
	uid, err := createSuperAdminAndMark(ctx, main.Raw, req.Admin)
	if err != nil {
		return resp, fmt.Errorf("create super admin: %w", err)
	}
	resp.SuperAdminID = uid
	resp.Steps = append(resp.Steps, fmt.Sprintf("super admin created (id=%d, username=%s)", uid, req.Admin.Username))
	resp.Steps = append(resp.Steps, "setup_state updated")

	// (7) 写 config.yaml(含 DSN/Redis/JWT secret/master_key/tls_cron_token);
	//     并据形态/环境自动把「客户自有域名 HTTPS」路径/命令写好 + 预置本地产物(best-effort)。
	configPath, cdNotes, err := writeConfig(s.cfg, s.configPath, req, jwtSecret, masterKey, tlsCronToken)
	if err != nil {
		return resp, fmt.Errorf("write config: %w", err)
	}
	resp.ConfigPath = configPath
	resp.Steps = append(resp.Steps, "config.yaml written: "+configPath)
	resp.Steps = append(resp.Steps, cdNotes...)

	// (8) 写 install.lock
	lockPath, err := writeLock(req)
	if err != nil {
		return resp, fmt.Errorf("write lock: %w", err)
	}
	resp.LockPath = lockPath
	resp.Steps = append(resp.Steps, "install.lock written: "+lockPath)

	resp.OK = true
	if s.OnComplete != nil {
		resp.WillAutoRestart = true
		resp.NextStepMessage = "安装成功，服务端将在数秒内自动重启加载新配置。"
	} else {
		resp.NextStepMessage = "安装成功，请重启 geo-server 进程以加载新配置。"
	}
	return resp, nil
}

// ProbeConvert 探测目标库是否是可「升级为独立中心」的既有节点库(向导转换分支用,只读)。
func (s *Service) ProbeConvert(_ context.Context, req DBTestReq) (ConvertProbeResp, error) {
	d, err := openTempDB(req.Host, req.Port, req.User, req.Password, req.Database)
	if err != nil {
		return ConvertProbeResp{}, fmt.Errorf("connect db: %w", err)
	}
	defer d.Close()
	p, err := convert.ProbeConvert(d.Raw)
	if err != nil {
		return ConvertProbeResp{}, err
	}
	return ConvertProbeResp{OK: true, Probe: p}, nil
}

// RunConvert 把目标既有节点库就地升级为独立中心,并在【本机】写出中心形态的 config + install.lock。
//
// 与 Run 的关键差异:不创建超管、不写 setup_state(复用既有库的超管与安装态);master_key 必须沿用原节点的值
// (用试解密硬校验);企业归属归零 + 清迁出标记 + 删本机解不开的系统模板。须用中心版二进制执行。
func (s *Service) RunConvert(ctx context.Context, req ConvertRunReq) (RunResp, error) {
	resp := RunResp{Steps: []string{}}
	if node.IsNode() {
		return resp, errors.New("当前是节点版二进制,无法升级为中心;请改用『中心版 geo-server(geo-system-release)』再执行升级")
	}
	if s.Installed() {
		return resp, errors.New("本机已安装(configs/install.lock 存在);同机原地升级请用 geoctl convert-from-node")
	}

	// (1) DB 连接
	main, err := openTempDB(req.Database.Host, req.Database.Port,
		req.Database.User, req.Database.Password, req.Database.Database)
	if err != nil {
		return resp, fmt.Errorf("connect db: %w", err)
	}
	defer main.Close()
	resp.Steps = append(resp.Steps, "database connected: "+main.Caps.Version)

	// (2) Redis 连接
	if _, err := s.TestRedis(ctx, req.Redis); err != nil {
		return resp, err
	}
	resp.Steps = append(resp.Steps, "redis ok")

	// (3) 探测:必须是既有节点库,且迁移非 dirty
	probe, err := convert.ProbeConvert(main.Raw)
	if err != nil {
		return resp, fmt.Errorf("probe db: %w", err)
	}
	if !probe.ExistingInstall {
		return resp, errors.New("目标库不是一个已安装的系统(setup_state.installed≠1),无法升级;请改用『全新安装』")
	}
	if probe.MigrationDirty {
		return resp, fmt.Errorf("目标库迁移处于 dirty 状态(version=%d),请先修复再升级", probe.MigrationVersion)
	}
	resp.Steps = append(resp.Steps, fmt.Sprintf("detected existing node db: %d enterprises, migration v%d",
		probe.EnterpriseCount, probe.MigrationVersion))

	// (4) master_key 试解密硬校验:错误密钥绝不放行(否则既有加密数据不可恢复)。
	mk := strings.TrimSpace(req.MasterKey)
	ok, tested, verr := convert.ValidateMasterKey(main.Raw, mk)
	if verr != nil {
		return resp, fmt.Errorf("master_key 格式非法(应为 64 hex 字符): %w", verr)
	}
	switch {
	case tested && !ok:
		return resp, errors.New("master_key 无法解开既有密文 —— 与原节点 config 不一致,已中止(绝不能用错误密钥继续)")
	case !tested && !req.ForceMasterKey:
		return resp, errors.New("库内无可校验 master_key 的本地密文样本,无法自动校验;确认与原节点完全一致后,请勾选『强制继续』再提交")
	case !tested:
		resp.Steps = append(resp.Steps, "master_key not auto-verified (no cipher sample); forced by operator")
	default:
		resp.Steps = append(resp.Steps, "master_key verified by trial-decrypt")
	}

	// (5) 跑前向迁移 + 数据订正(单事务)。客户余额/算力/业务数据原样保留。
	rep, err := convert.ApplyConvert(main.Raw, convert.Options{
		AgentIDs:                 req.AgentIDs, // 空=所有 parent_agent_id>0 的企业归直属
		DeleteEncryptedTemplates: true,
		RunMigrations:            true,
	})
	if err != nil {
		return resp, fmt.Errorf("apply convert: %w", err)
	}
	resp.Steps = append(resp.Steps,
		"migrations applied",
		fmt.Sprintf("enterprises reassigned to direct: %d", rep.EnterprisesReassigned),
		fmt.Sprintf("migration flags cleared: %d", rep.MigrationFlagsCleared),
		fmt.Sprintf("encrypted system templates deleted: %d", rep.TemplatesDeleted))

	// (6) 生成 jwt/tls 令牌(新机器无既有会话,jwt 新生成无副作用);master_key 沿用原节点值(req.MasterKey)。
	jwtSecret, err := genHex(48)
	if err != nil {
		return resp, fmt.Errorf("gen jwt secret: %w", err)
	}
	tlsCronToken, err := genHex(24)
	if err != nil {
		return resp, fmt.Errorf("gen tls_cron_token: %w", err)
	}

	// (7) 写中心形态 config(中心二进制 node.IsNode()=false → 自然 central,不写 license)。复用 writeConfig,master_key 用沿用值。
	cfgReq := RunReq{Database: req.Database, Redis: req.Redis, Site: req.Site}
	configPath, cdNotes, err := writeConfig(s.cfg, s.configPath, cfgReq, jwtSecret, mk, tlsCronToken)
	if err != nil {
		return resp, fmt.Errorf("write config: %w", err)
	}
	resp.ConfigPath = configPath
	resp.Steps = append(resp.Steps, "config.yaml written (central mode): "+configPath)
	resp.Steps = append(resp.Steps, cdNotes...)

	// (8) 写 install.lock(复用既有超管,不新建账号、不动 setup_state)
	lockPath, err := writeConvertLock(req.Site)
	if err != nil {
		return resp, fmt.Errorf("write lock: %w", err)
	}
	resp.LockPath = lockPath
	resp.Steps = append(resp.Steps, "install.lock written: "+lockPath)

	resp.OK = true
	if s.OnComplete != nil {
		resp.WillAutoRestart = true
		resp.NextStepMessage = "升级成功,服务端将在数秒内自动以中心形态重启。登录后请配置你自己的 LLM/媒体凭证。"
	} else {
		resp.NextStepMessage = "升级成功,请重启 geo-server 以中心形态加载。登录后请配置你自己的 LLM/媒体凭证。"
	}
	return resp, nil
}

// TriggerComplete 异步调用 OnComplete,handler 完成响应后再触发(避免 Shutdown 死锁)。
func (s *Service) TriggerComplete() {
	if s.OnComplete != nil {
		go s.OnComplete()
	}
}

// ─── 私有辅助函数 ───────────────────────────────────────────────────────────

// createSuperAdminAndMark 用单事务保证两步原子性。
func createSuperAdminAndMark(ctx context.Context, d *sql.DB, req AdminReq) (int64, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), 12)
	if err != nil {
		return 0, err
	}
	display := strings.TrimSpace(req.DisplayName)
	if display == "" {
		display = req.Username
	}

	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	r, err := tx.ExecContext(ctx, `INSERT INTO users
		(tenant_id, username, email, password_hash, role, display_name, status, created_at, updated_at)
		VALUES (0, ?, ?, ?, 'super_admin', ?, 1, NOW(), NOW())`,
		req.Username, req.Email, string(hash), display)
	if err != nil {
		return 0, err
	}
	id, _ := r.LastInsertId()

	cur := version.Current()
	if _, err = tx.ExecContext(ctx, `INSERT INTO setup_state
		(installed, version_at_install, installed_at, created_at, updated_at)
		VALUES (1, ?, NOW(), NOW(), NOW())`, cur.Version); err != nil {
		return 0, err
	}

	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func writeConfig(base *config.Config, path string, req RunReq, jwtSecret, masterKey, tlsCronToken string) (string, []string, error) {
	out := *base
	// multiStatements=true 必须保留:启动期 AutoMigrate 跑后续 migration 同样需要多语句。
	// 风险面有限:应用代码全走 gorm 参数化 SQL,没有用户输入直接拼接到 SQL 的路径。
	// 强制 collation:有些 MySQL 服务器 server-level 默认是 latin1/utf8,
	// 不显式指 collation 会在写中文时报 Error 1366 (Incorrect string value)。
	out.Database.DSN = fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&collation=utf8mb4_unicode_ci&parseTime=True&loc=Local&multiStatements=true",
		req.Database.User, req.Database.Password,
		req.Database.Host, req.Database.Port, req.Database.Database)
	out.Database.Driver = "mysql"
	out.Redis.Addr = req.Redis.Addr
	out.Redis.Password = req.Redis.Password
	out.Redis.DB = req.Redis.DB
	out.JWT.Secret = jwtSecret
	out.Crypto.MasterKey = masterKey
	out.Site.TLSCronToken = tlsCronToken
	if strings.TrimSpace(req.Site.URL) != "" {
		out.Site.URL = strings.TrimSpace(req.Site.URL)
	}
	if strings.TrimSpace(req.Site.Name) != "" {
		out.Site.Name = strings.TrimSpace(req.Site.Name)
	}
	// 独立节点构建:固化 node 模式 + 写入授权密钥(中心地址已编译进二进制,不写 config)。
	if node.IsNode() {
		out.Node.Mode = "node"
		out.Node.LicenseKey = strings.TrimSpace(req.LicenseKey)
		// 节点默认监听 8300(区分中心 8200);仅在未自定义(空或沿用中心默认)时落默认值,尊重显式自定义端口。
		if a := strings.TrimSpace(out.Server.Addr); a == "" || a == config.DefaultCentralAddr {
			out.Server.Addr = config.DefaultNodeAddr
		}
	}

	// 客户自有域名 HTTPS:据形态/环境自动把路径与 nginx 命令写成就地可用值(免运维手改/猜路径)。
	applyCustomDomainDefaults(&out)

	abs, _ := filepath.Abs(path)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", nil, err
	}
	b, err := yaml.Marshal(out)
	if err != nil {
		return "", nil, err
	}
	// 原子写:先写 tmp 再 rename,防止崩溃时 yaml 残缺。
	tmp := abs + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", nil, err
	}
	if err := os.Rename(tmp, abs); err != nil {
		return "", nil, err
	}
	// 配置已就位,尽力把 nginx 站点文件 + 证书/ACME 目录预置好(best-effort,失败只记说明、不影响安装)。
	return abs, provisionCustomDomain(&out), nil
}

func writeLock(req RunReq) (string, error) {
	abs, _ := filepath.Abs(InstallLockFile)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	cur := version.Current()
	content := fmt.Sprintf("version: %s\ntag: %s\ninstalled_at: %s\nadmin_username: %s\nsite_url: %s\n",
		cur.Version, cur.BuildTag, time.Now().Format(time.RFC3339), req.Admin.Username, req.Site.URL)
	if err := os.WriteFile(abs, []byte(content), 0o600); err != nil {
		return "", err
	}
	return abs, nil
}

// writeConvertLock 为「节点→中心」升级写 install.lock(复用既有库的超管,故无 admin_username,以标记串占位)。
func writeConvertLock(site SiteReq) (string, error) {
	abs, _ := filepath.Abs(InstallLockFile)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	cur := version.Current()
	content := fmt.Sprintf("version: %s\ntag: %s\ninstalled_at: %s\nadmin_username: %s\nsite_url: %s\n",
		cur.Version, cur.BuildTag, time.Now().Format(time.RFC3339), "(converted-from-node)", site.URL)
	if err := os.WriteFile(abs, []byte(content), 0o600); err != nil {
		return "", err
	}
	return abs, nil
}

// genHex 生成 nBytes 字节随机数据的 hex 编码字符串(长度 = nBytes*2)。
func genHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := stdrand.Read(b); err != nil {
		return "", err
	}
	return stdhex.EncodeToString(b), nil
}

func checkWriteable(dirs ...string) bool {
	for _, d := range dirs {
		abs, _ := filepath.Abs(d)
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return false
		}
		probe := filepath.Join(abs, ".geo_writetest")
		f, err := os.Create(probe)
		if err != nil {
			return false
		}
		_ = f.Close()
		if err := os.Remove(probe); err != nil {
			return false
		}
	}
	return true
}

func extractRedisVersion(info string) string {
	const key = "redis_version:"
	idx := strings.Index(info, key)
	if idx < 0 {
		return "unknown"
	}
	rest := info[idx+len(key):]
	for i, c := range rest {
		if c == '\r' || c == '\n' {
			return rest[:i]
		}
	}
	return rest
}
