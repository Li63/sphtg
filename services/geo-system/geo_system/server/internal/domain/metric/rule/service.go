// service.go metric_rules 的 CRUD 与"启动期 seed 内置规则"。
package rule

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

// ErrNotFound 规则不存在。
var ErrNotFound = errors.New("metric/rule: not found")

// Service 规则域服务。
type Service struct {
	db *gorm.DB

	lastReportMu sync.RWMutex
	lastReport   *SeedReport
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// List 列表(可选 enabled / keyword 过滤)。
//
// keyword 走 LIKE 模糊;为防 % / _ 被解读为 SQL 通配符,显式 escape + ESCAPE 子句。
func (s *Service) List(ctx context.Context, onlyEnabled bool, keyword string) ([]*Rule, error) {
	q := s.db.WithContext(ctx).Model(&Rule{})
	if onlyEnabled {
		q = q.Where("enabled = ?", 1)
	}
	if kw := strings.TrimSpace(keyword); kw != "" {
		esc := escapeLike(kw)
		q = q.Where("platform_code LIKE ? ESCAPE '\\\\' OR platform_name LIKE ? ESCAPE '\\\\'", "%"+esc+"%", "%"+esc+"%")
	}
	var rows []*Rule
	if err := q.Order("is_system DESC, platform_code ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// escapeLike 见 metric/repository.go 同名实现;子包独立写一份避免循环 import。
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// GetByCode 按 code 取(scheduler 给 RuleProber 用)。
func (s *Service) GetByCode(ctx context.Context, code string) (*Rule, error) {
	var r Rule
	err := s.db.WithContext(ctx).Where("platform_code = ?", code).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Get 按 id 取(admin 端编辑用)。
func (s *Service) Get(ctx context.Context, id int64) (*Rule, error) {
	var r Rule
	err := s.db.WithContext(ctx).First(&r, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Save 新建 / 更新(按 ID 区分)。**admin 端编辑入口**:置 user_modified=1,
// 此后启动期 seed 不再覆盖这条规则(保留 admin 调参)。seed 自身走 s.db.Save 不经过本方法,不会误置标记。
func (s *Service) Save(ctx context.Context, r *Rule) error {
	r.UserModified = 1
	if r.ID == 0 {
		return s.db.WithContext(ctx).Create(r).Error
	}
	return s.db.WithContext(ctx).Save(r).Error
}

// SetEnabled 启用 / 禁用(系统内置不禁止禁用,但 UI 应当二次确认)。
// **admin 端入口**:同时置 user_modified=1,防 admin 禁用的平台被启动期 seed 重新启用。
func (s *Service) SetEnabled(ctx context.Context, id int64, enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	return s.db.WithContext(ctx).Model(&Rule{}).Where("id = ?", id).
		Updates(map[string]any{"enabled": v, "user_modified": 1}).Error
}

// Delete 软删(系统内置 in_system=1 时禁删,由 handler 层校验)。
func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.db.WithContext(ctx).Delete(&Rule{}, id).Error
}

// SeedDefaults 启动期幂等写入内置规则。
//
// 已经存在(按 platform_code 命中)的规则:
//   - admin 改过(user_modified=1)→ 保留,不覆盖,避免反复盖掉运维调参
//   - 未改过(user_modified=0)→ 用新 seed 内容覆盖(便于 release 升级带新 selector;
//     中心与节点重发包重启即自动刷新,无需 reset/SQL)
//
// 这是与 sale/client 同步的关键钩子:每次豆包/DeepSeek 改版,在 BuiltinRules()
// 里更新 selector,部署后服务端自动接收最新版本。
//
// **每条规则单独 try/catch**:一个平台 seed 失败不阻断另一个;最后聚合所有错误一次返回。
// 这避免了"豆包模型 marshal 失败 → DeepSeek 也被跳过"的连锁问题。
func (s *Service) SeedDefaults(ctx context.Context) error {
	return s.ResetDefaults(ctx, false)
}

// SeedReport.items 字段初始化:同样防 null 传到前端。
// 这里通过 newSeedReport helper 保证创建时 Items 是 []SeedItem{} 非 nil。
func newSeedReport() *SeedReport {
	return &SeedReport{
		At:    time.Now().Format(time.RFC3339),
		Items: []SeedItem{},
	}
}

// ResetDefaults 重置内置规则。
//
//   - force=false:admin 改过(user_modified=1)的规则保留(启动期用)
//   - force=true:**强制覆盖**所有内置规则,无视 user_modified,并把它们归位为 seed 托管(超管"重置默认规则"按钮用)
//
// 每条规则独立 try/catch,聚合错误统一返回。
// 同时把每条 seed 的结果存到 LastSeedReport,给 /diagnose 看。
func (s *Service) ResetDefaults(ctx context.Context, force bool) error {
	var errs []string
	report := newSeedReport()
	for _, defaults := range BuiltinRules() {
		if err := s.seedOne(ctx, defaults, force); err != nil {
			report.Items = append(report.Items, SeedItem{
				PlatformCode: defaults.PlatformCode, OK: false, Error: err.Error(),
			})
			errs = append(errs, defaults.PlatformCode+": "+err.Error())
		} else {
			report.Items = append(report.Items, SeedItem{
				PlatformCode: defaults.PlatformCode, OK: true,
			})
		}
	}
	s.lastReportMu.Lock()
	s.lastReport = report
	s.lastReportMu.Unlock()
	if len(errs) > 0 {
		return errors.New("seed metric rules: " + strings.Join(errs, " | "))
	}
	return nil
}

// SeedItem / SeedReport 给诊断接口用。
type SeedItem struct {
	PlatformCode string `json:"platform_code"`
	OK           bool   `json:"ok"`
	Error        string `json:"error,omitempty"`
}
type SeedReport struct {
	At    string     `json:"at"`
	Items []SeedItem `json:"items"`
}

// DiagnoseInfo 给 admin 诊断面板用。
type DiagnoseInfo struct {
	// DBCount metric_rules 表实际记录数(GORM 软删过滤后)
	DBCount int64 `json:"db_count"`
	// EnabledCount enabled=1 的数量
	EnabledCount int64 `json:"enabled_count"`
	// SystemCount is_system=1 的数量
	SystemCount int64 `json:"system_count"`
	// BuiltinCount 当前 seed.go 里定义的内置规则数(代码里)
	BuiltinCount int `json:"builtin_count"`
	// BuiltinCodes 当前 seed.go 内置规则的 platform_code 列表
	BuiltinCodes []string `json:"builtin_codes"`
	// MissingBuiltins 内置规则中"DB 里没有的"——这是用户最关心的
	MissingBuiltins []string `json:"missing_builtins"`
	// LastSeedReport 最近一次 SeedDefaults/ResetDefaults 的执行结果
	LastSeedReport *SeedReport `json:"last_seed_report,omitempty"`
}

// Diagnose 诊断当前 metric_rules 表与代码内置的一致性。
//
// admin "平台规则"页顶部展示这个,让运维一眼看到"豆包/DeepSeek 在不在 DB 里"。
//
// **重要**:所有 slice 字段都用 make 初始化为空切片(非 nil)。
// 否则 json.Marshal(nil slice) 输出 null,前端 `.length` 直接 throw,Vue 整页崩溃。
func (s *Service) Diagnose(ctx context.Context) (*DiagnoseInfo, error) {
	info := &DiagnoseInfo{
		BuiltinCodes:    []string{},
		MissingBuiltins: []string{},
	}

	// 内置规则
	builtins := BuiltinRules()
	info.BuiltinCount = len(builtins)
	builtinCodes := make(map[string]bool, len(builtins))
	for _, b := range builtins {
		info.BuiltinCodes = append(info.BuiltinCodes, b.PlatformCode)
		builtinCodes[b.PlatformCode] = true
	}

	// DB 统计
	if err := s.db.WithContext(ctx).Model(&Rule{}).Count(&info.DBCount).Error; err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Model(&Rule{}).Where("enabled = 1").Count(&info.EnabledCount).Error; err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Model(&Rule{}).Where("is_system = 1").Count(&info.SystemCount).Error; err != nil {
		return nil, err
	}

	// 缺失的内置规则(代码里有但 DB 里没有,这就是用户"为什么没显示"的真凶)
	var dbCodes []string
	if err := s.db.WithContext(ctx).Model(&Rule{}).
		Where("platform_code IN ?", info.BuiltinCodes).
		Pluck("platform_code", &dbCodes).Error; err != nil {
		return nil, err
	}
	dbCodeSet := make(map[string]bool, len(dbCodes))
	for _, c := range dbCodes {
		dbCodeSet[c] = true
	}
	for code := range builtinCodes {
		if !dbCodeSet[code] {
			info.MissingBuiltins = append(info.MissingBuiltins, code)
		}
	}

	// 最近 seed 报告
	s.lastReportMu.RLock()
	info.LastSeedReport = s.lastReport
	s.lastReportMu.RUnlock()

	return info, nil
}

func (s *Service) seedOne(ctx context.Context, defaults Rule, force bool) error {
	var existing Rule
	err := s.db.WithContext(ctx).
		Where("platform_code = ?", defaults.PlatformCode).
		First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		defaults.IsSystem = 1
		return s.db.WithContext(ctx).Create(&defaults).Error
	}
	if err != nil {
		return err
	}
	// 非 force 模式下,admin 改过(user_modified=1)→ 跳过覆盖,保留运维调参。
	// 用显式标记而非 updated_at-created_at 启发式:后者会被本 seedOne 的覆盖 Save 自污染
	//(GORM autoUpdateTime + 列 ON UPDATE CURRENT_TIMESTAMP 把 updated_at 刷成 now,created_at 保留),
	// 导致存量实例重启后对内置规则一律误判已改过而跳过、发版规则刷不进 DB(节点尤其无 reset 兜底)。见迁移 0079。
	if !force && existing.UserModified == 1 {
		return nil
	}
	defaults.ID = existing.ID
	defaults.IsSystem = 1
	defaults.CreatedAt = existing.CreatedAt
	// seed/force 覆盖后归位为"seed 托管"(UserModified=0,struct 零值即是):
	// admin 再改才会重新置 1。force reset 因此能把被 admin 改过的规则拉回 seed 托管。
	return s.db.WithContext(ctx).Save(&defaults).Error
}
