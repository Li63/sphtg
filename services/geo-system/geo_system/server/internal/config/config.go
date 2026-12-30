// Package config 加载 configs/config.yaml 并提供默认值兜底。
//
// 流程：
//   - 应用启动时调 Load(path)
//   - 未装态：configs/config.yaml 不存在 → 返回 DefaultConfig()，安装向导跑完后写入
//   - 已装态：configs/config.yaml 存在 → yaml 解码 + 默认值合并
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// 默认监听地址:中心实例 8200,独立节点 8300(便于同机共存、避免与中心端口冲突)。
const (
	DefaultCentralAddr = ":8200"
	DefaultNodeAddr    = ":8300"
)

// Config 顶层配置。
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Redis    RedisConfig    `yaml:"redis"`
	JWT      JWTConfig      `yaml:"jwt"`
	Crypto   CryptoConfig   `yaml:"crypto"`
	Storage  StorageConfig  `yaml:"storage"`
	Logger   LoggerConfig   `yaml:"logger"`
	CORS     CORSConfig     `yaml:"cors"`
	Site     SiteConfig     `yaml:"site"`
	Release  ReleaseConfig  `yaml:"release"`
	Node     NodeConfig     `yaml:"node"`
	// PyBrowser:独立 Python 浏览器执行服务(geo-pybrowser)子进程。默认关闭 → 不启动,
	// 现有 Go 浏览器路径不受影响。详见 docs/pybrowser-migration-design.md。
	PyBrowser PyBrowserConfig `yaml:"pybrowser"`
}

// PyBrowserConfig 控制 geo-pybrowser 子进程(由 geo-server 全权托管,出厂默认启用)。
type PyBrowserConfig struct {
	Enabled  bool   `yaml:"enabled"`  // 默认 true(见 Default()):geo-server 解压并 spawn 子进程;显式 false 可关
	BinPath  string `yaml:"bin_path"` // 显式二进制;空则按 缓存→本地archive→中心拉取 顺序解析
	Host     string `yaml:"host"`     // 默认 127.0.0.1(恒回环)
	Port     int    `yaml:"port"`     // 默认 8230
	Driver   string `yaml:"driver"`   // patchright(默认)/ playwright / drissionpage
	Headless *bool  `yaml:"headless"` // 默认 true;指针区分"未配置"与"显式 false"
	// DistArchive 本地 geo-pybrowser tar.gz(中心:随 release 下发)。空则用默认 <exeDir>/dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz。
	DistArchive string `yaml:"dist_archive"`
	// DistURL 节点运行期从中心拉取 tar.gz 的 URL(决策#4)。空=不拉取。DistToken=Bearer。
	DistURL   string `yaml:"dist_url"`
	DistToken string `yaml:"dist_token"`
	// ExternalURL/ExternalToken 外部模式(本地联调/混合部署):非空时不 spawn,直接连已在跑的
	// geo-pybrowser(如 sidecar 容器,http://127.0.0.1:8230 + 固定 token)。
	ExternalURL   string `yaml:"external_url"`
	ExternalToken string `yaml:"external_token"`
	// CallbackBaseURL 是 geo-pybrowser 回调 geo-server 时可达的基址。留空时默认使用
	// 127.0.0.1:<server-port>(托管子进程模式)；容器 sidecar 应配置服务 DNS，例如
	// http://geo-server:8200。不得包含 portal 路径或鉴权信息。
	CallbackBaseURL string `yaml:"callback_base_url"`
}

// HeadlessOrDefault headless 默认 true(生产恒 headless)。
func (c PyBrowserConfig) HeadlessOrDefault() bool {
	if c.Headless == nil {
		return true
	}
	return *c.Headless
}

type ServerConfig struct {
	Addr                    string        `yaml:"addr"`
	Mode                    string        `yaml:"mode"`
	TrustedProxies          []string      `yaml:"trusted_proxies"`
	OutboundDevAllowedHosts []string      `yaml:"outbound_dev_allowed_hosts"` // 仅 mode=debug：允许安全出站访问这些本机/内网开发主机
	ReadTimeout             time.Duration `yaml:"read_timeout"`
	WriteTimeout            time.Duration `yaml:"write_timeout"`
	ShutdownTimeout         time.Duration `yaml:"shutdown_timeout"`
}

type DatabaseConfig struct {
	Driver          string        `yaml:"driver"`
	DSN             string        `yaml:"dsn"`
	MaxOpenConns    int           `yaml:"max_open_conns"`
	MaxIdleConns    int           `yaml:"max_idle_conns"`
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime"`
}

type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

type JWTConfig struct {
	Secret    string        `yaml:"secret"`
	AccessTTL time.Duration `yaml:"access_ttl"`
	AdminTTL  time.Duration `yaml:"admin_ttl"`
	Issuer    string        `yaml:"issuer"`
}

type CryptoConfig struct {
	// MasterKey AES-256-GCM 主密钥，hex 编码的 32 字节。
	// 用于加密 sale_api_provider.api_key_cipher 等敏感字段。
	MasterKey string `yaml:"master_key"`
}

type StorageConfig struct {
	Root        string `yaml:"root"`
	UploadsDir  string `yaml:"uploads_dir"`
	LogsDir     string `yaml:"logs_dir"`
	TmpDir      string `yaml:"tmp_dir"`
	VectorsDir  string `yaml:"vectors_dir"`
	ReleasesDir string `yaml:"releases_dir"`
	DistDir     string `yaml:"dist_dir"` // 静态分发产物(pybrowser 等),默认 "dist"
}

type LoggerConfig struct {
	Level      string `yaml:"level"`
	Filename   string `yaml:"filename"`
	MaxSizeMB  int    `yaml:"max_size_mb"`
	MaxBackups int    `yaml:"max_backups"`
	MaxAgeDays int    `yaml:"max_age_days"`
}

type CORSConfig struct {
	Enabled      bool     `yaml:"enabled"`
	AllowOrigins []string `yaml:"allow_origins"`
}

type SiteConfig struct {
	URL  string `yaml:"url"`
	Name string `yaml:"name"`

	// 自定义域名 + autocert(M14a)
	//   AutocertEnabled:true 时 server 在 443 监听 + 80 端口起 HTTP-01 challenge + HTTP→HTTPS 重定向
	//   AutocertEmail:ACME 注册邮箱(可空,推荐填,Let's Encrypt 过期前提醒)
	//   AutocertCacheDir:证书落盘目录,默认 storage/certs;空字符串 → 走 storage 计算
	AutocertEnabled  bool   `yaml:"autocert_enabled"`
	AutocertEmail    string `yaml:"autocert_email"`
	AutocertCacheDir string `yaml:"autocert_cache_dir"`

	// 自有域名证书目录(stock nginx 变量证书方案):
	//   CustomCertsDir   存放各自有域名证书的根目录 <dir>/<域名>/{fullchain.pem,privkey.pem};
	//                    必须与 nginx 配置里读取的路径一致(默认 /www/wwwroot/geo/certs)。
	//                    手动上传写这里 + .manual 标记;cron 自动签也写这里(跳过带 .manual 的)。
	//   TLSCronToken     /api/v1/public/tls-pending 的访问令牌(供本机 cron 脚本拉取待签域名);留空=该接口关闭。
	CustomCertsDir string `yaml:"custom_certs_dir"`
	TLSCronToken   string `yaml:"tls_cron_token"`

	// 客户自有域名 server_name 清单维护(stock nginx 方案,共享 IP 混部必需):
	//   stock nginx 不会按需接管任意 host,必须把已接入的客户域名写进某 server 块的 server_name。
	//   geo-server 据库内「已接入域名集合」(代理白标已校验 + 企业官网已发布且有 ICP)自动维护
	//   CustomDomainsConf 文件并 nginx reload。该文件被 geo-nginx-stock.conf 的客户块 include。
	//   - NginxReconcileEnabled:false(默认)时彻底关闭对账(Windows 开发 / 未用 stock 方案时保持 no-op);
	//     true 时才写文件 + 跑 NginxTestCmd / NginxReloadCmd。
	//   - 命令经 sh -c 执行,Go 进程(通常 www)需有权限,建议配 sudo NOPASSWD(见 docs/custom-domain-tls.md)。
	NginxReconcileEnabled bool   `yaml:"nginx_reconcile_enabled"`
	CustomDomainsConf     string `yaml:"custom_domains_conf"` // server_name 清单文件,默认 /www/wwwroot/geo/geo-customer-domains.conf
	NginxTestCmd          string `yaml:"nginx_test_cmd"`      // 配置校验命令,默认 "nginx -t"
	NginxReloadCmd        string `yaml:"nginx_reload_cmd"`    // reload 命令,默认 "nginx -s reload"
}

// ReleaseConfig 「中心现编现打」发布包(P6.2)。仅中心实例需要,且要求宿主装有 Go 工具链。
type ReleaseConfig struct {
	SourceDir  string `yaml:"source_dir"`  // server 模块根目录(含 go.mod 与 ./cmd/geo-server);空=回落到工作目录下 source/(发布包自带);该目录不存在时打包功能自动置灰
	GoBin      string `yaml:"go_bin"`      // go 可执行路径,默认 "go";宿主未装时可在后台一键自动安装(落地 storage/toolchain)
	TargetOS   string `yaml:"target_os"`   // 默认目标 GOOS,默认 linux
	TargetArch string `yaml:"target_arch"` // 默认目标 GOARCH,默认 amd64
	GoProxy    string `yaml:"go_proxy"`    // 构建时 GOPROXY(空=不覆盖宿主环境);如 https://goproxy.cn,direct。源码自带 vendor 时通常无需配置
	// 注:节点 geo-server 恒以 CGO 构建(内置 embedding 后端是 cgo),中心须备 gcc(同平台)或 zig(跨平台)。
	// 旧的 cgo_enabled 开关已废弃移除——曾因示例默认 false 被运维照抄、导致节点反复编出无 embedding 的 stub 包。
}

// NodeConfig 运行形态(P6.3)。central=中心实例(默认);node=代理独立节点,资金/算力/媒体回中心。
// 注:中心对接基础 URL 不在此配置 —— 由超管在打包时编译进二进制(-ldflags),代理不可改。
type NodeConfig struct {
	Mode       string `yaml:"mode"`        // "central"(默认) | "node"
	LicenseKey string `yaml:"license_key"` // node 模式:中心签发的授权密钥
}

// Default 返回未配置时的默认值。安装向导跑前 main 也得能起来，所以默认值必须可用。
func Default() *Config {
	headlessOn := true
	return &Config{
		Server: ServerConfig{
			Addr:            DefaultCentralAddr,
			Mode:            "release",
			ReadTimeout:     30 * time.Second,
			WriteTimeout:    0,
			ShutdownTimeout: 30 * time.Second,
		},
		Database: DatabaseConfig{
			Driver:          "mysql",
			MaxOpenConns:    50,
			MaxIdleConns:    10,
			ConnMaxLifetime: time.Hour,
		},
		Redis: RedisConfig{
			Addr: "127.0.0.1:6379",
			DB:   0,
		},
		JWT: JWTConfig{
			AccessTTL: 168 * time.Hour, // 7 天
			AdminTTL:  4 * time.Hour,
			Issuer:    "geo-server",
		},
		Storage: StorageConfig{
			Root:        "./storage",
			UploadsDir:  "uploads",
			LogsDir:     "logs",
			TmpDir:      "tmp",
			VectorsDir:  "vectors",
			ReleasesDir: "releases",
			DistDir:     "dist",
		},
		Logger: LoggerConfig{
			Level:      "info",
			Filename:   "./storage/logs/geo-server.log",
			MaxSizeMB:  100,
			MaxBackups: 10,
			MaxAgeDays: 30,
		},
		CORS: CORSConfig{
			Enabled:      true,
			AllowOrigins: []string{"http://localhost:5173", "http://localhost:5174"},
		},
		Site: SiteConfig{
			Name:           "元序界 GEO",
			CustomCertsDir: "/www/wwwroot/geo/certs", // 与 nginx 变量证书读取路径一致;按需在 config 覆盖
		},
		Release: ReleaseConfig{
			SourceDir:  "source", // 发布包自带源码在工作目录下 source/;装有 go 工具链时中心即可"现编现打"节点发布包
			GoBin:      "go",
			TargetOS:   "linux",
			TargetArch: "amd64",
		},
		Node: NodeConfig{
			Mode: "central",
		},
		// geo-pybrowser 子进程:出厂默认【启用】,由 geo-server 全权托管(spawn:解压 <exeDir>/dist/pybrowser
		// 的冻结二进制 → 拉起 → 崩溃退避重启 → 卡死强杀重启 → 优雅停机)。与引擎默认 python 对齐,不依赖 docker/外部托管。
		// 找不到二进制(未随包下发 / Windows 开发机)时 Start 只 Warn 跳过,Go 浏览器路径不受影响。
		PyBrowser: PyBrowserConfig{
			Enabled:  true,
			Host:     "127.0.0.1",
			Port:     8230,
			Driver:   "patchright",
			Headless: &headlessOn,
		},
	}
}

// Load 从 path 解析 yaml；不存在时返回 Default()（用于未装态启动）。
func Load(path string) (*Config, error) {
	cfg := Default()

	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}

	b, err := os.ReadFile(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("read config: %w", err)
	}

	if err := yaml.Unmarshal(b, cfg); err != nil {
		return nil, fmt.Errorf("decode yaml %s: %w", abs, err)
	}

	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Save 把配置序列化写回 path(同目录 tmp + rename 原子落盘,0600)。
//
// 用于运行时持久化少量被超管动作改动的项(如「系统状态」一键开启自有域名 HTTPS 后写回
// site.nginx_reconcile_enabled / 路径 / 令牌),使其重启后仍生效。整份重写,与安装向导写法一致
// (config.yaml 本就是机器生成、无注释)。调用方需自行串行化并发写。
func Save(c *Config, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	b, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmp := abs + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write tmp config: %w", err)
	}
	if err := os.Rename(tmp, abs); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}

// normalize 给空字段补默认，使 yaml 里漏写的项不至于让 server 起不来。
func (c *Config) normalize() error {
	c.Server.Addr = strings.TrimSpace(c.Server.Addr)
	if c.Server.Addr == "" {
		// 未显式配置监听地址时,按形态取默认端口:独立节点 8300,中心 8200。
		if strings.TrimSpace(c.Node.Mode) == "node" {
			c.Server.Addr = DefaultNodeAddr
		} else {
			c.Server.Addr = DefaultCentralAddr
		}
	}
	c.Server.Mode = strings.TrimSpace(c.Server.Mode)
	if c.Server.Mode == "" {
		c.Server.Mode = "release"
	}
	if c.Server.Mode != "debug" {
		// 开发白名单不得因配置文件误带入生产；release 模式始终 fail closed。
		c.Server.OutboundDevAllowedHosts = nil
	} else {
		for i := range c.Server.OutboundDevAllowedHosts {
			c.Server.OutboundDevAllowedHosts[i] = strings.TrimSpace(c.Server.OutboundDevAllowedHosts[i])
		}
	}
	if c.Server.ShutdownTimeout <= 0 {
		c.Server.ShutdownTimeout = 30 * time.Second
	}

	if strings.TrimSpace(c.Database.Driver) == "" {
		c.Database.Driver = "mysql"
	}

	if c.Storage.Root == "" {
		c.Storage.Root = "./storage"
	}
	if c.Storage.UploadsDir == "" {
		c.Storage.UploadsDir = "uploads"
	}
	if c.Storage.LogsDir == "" {
		c.Storage.LogsDir = "logs"
	}
	if c.Storage.TmpDir == "" {
		c.Storage.TmpDir = "tmp"
	}
	if c.Storage.VectorsDir == "" {
		c.Storage.VectorsDir = "vectors"
	}
	if c.Storage.ReleasesDir == "" {
		c.Storage.ReleasesDir = "releases"
	}
	if c.Storage.DistDir == "" {
		c.Storage.DistDir = "dist"
	}

	if c.JWT.Issuer == "" {
		c.JWT.Issuer = "geo-server"
	}
	if c.JWT.AccessTTL <= 0 {
		c.JWT.AccessTTL = 168 * time.Hour
	}
	if c.JWT.AdminTTL <= 0 {
		c.JWT.AdminTTL = 4 * time.Hour
	}

	if c.Site.Name == "" {
		c.Site.Name = "元序界 GEO"
	}
	if strings.TrimSpace(c.Site.CustomCertsDir) == "" {
		// 与 Default() 一致兜底,避免 yaml 显式写空把手动上传证书功能静默关闭。
		c.Site.CustomCertsDir = "/www/wwwroot/geo/certs"
	}
	if strings.TrimSpace(c.Site.CustomDomainsConf) == "" {
		// 与 deploy/nginx/geo-nginx-stock.conf 的 include 路径一致。
		c.Site.CustomDomainsConf = "/www/wwwroot/geo/geo-customer-domains.conf"
	}
	if strings.TrimSpace(c.Site.NginxTestCmd) == "" {
		c.Site.NginxTestCmd = "nginx -t"
	}
	if strings.TrimSpace(c.Site.NginxReloadCmd) == "" {
		c.Site.NginxReloadCmd = "nginx -s reload"
	}

	if strings.TrimSpace(c.Release.SourceDir) == "" {
		// 空=回落到工作目录下 source/(发布包自带源码)。目录不存在时 ReleaseService.Ready() 自会置灰,无副作用。
		c.Release.SourceDir = "source"
	}
	if strings.TrimSpace(c.Release.GoBin) == "" {
		c.Release.GoBin = "go"
	}
	if strings.TrimSpace(c.Release.TargetOS) == "" {
		c.Release.TargetOS = "linux"
	}
	if strings.TrimSpace(c.Release.TargetArch) == "" {
		c.Release.TargetArch = "amd64"
	}
	if strings.TrimSpace(c.Node.Mode) == "" {
		c.Node.Mode = "central"
	}
	return nil
}

// StoragePath 拼出 storage 下的子目录绝对路径，并确保存在。
func (c *Config) StoragePath(sub string) (string, error) {
	abs, err := filepath.Abs(filepath.Join(c.Storage.Root, sub))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	return abs, nil
}
