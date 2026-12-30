// Package systemsettings 是平台级 KV 配置中心。
//
// 用途:
//   - 超管在 UI 上调参,所有模块立即生效(5s 内)
//   - worker 并发数、自注册开关、密码长度等"运行时"配置,不需要重启
//
// 存储:
//
//	system_settings 表(已存在),按 (category, setting_key) 唯一。
//
// 缓存:
//
//	进程内 5s TTL 内存 cache。读多写少;过期后下次读触发 reload。
//	写操作主动 Invalidate,让本进程立即生效。
package systemsettings

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

// Setting 对应 system_settings 表。
type Setting struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	Category     string    `gorm:"size:40;not null;default:''" json:"category"`
	SettingKey   string    `gorm:"column:setting_key;size:80;not null" json:"key"`
	SettingValue string    `gorm:"column:setting_value;type:text;not null" json:"value"`
	Description  string    `gorm:"size:200;not null;default:''" json:"description"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (Setting) TableName() string { return "system_settings" }

// Spec 定义一项配置的元信息(默认值 + 类型 + 描述)。
//
// 业务代码调 svc.Bool("security", "allow_self_signup") 拿当前值;
// 调用前需要在 RegisterDefaults 里注册过(Type+Default)。
type Spec struct {
	Category    string
	Key         string
	Label       string // 中文展示名(配置页字段标签);空则前端回退显示 Key
	Type        string // "string" / "int" / "bool"
	Default     string // 字符串形式,被 ToInt/ToBool 解析
	Description string
	// Secret 敏感值(如打码平台 API token):List 不回显真实值(只给"是否已配置")、
	// Save 收到空值时保留原值不覆盖。防止密钥经设置页明文回传浏览器 / 被误清空。
	Secret bool
}

// Service 系统设置域服务(单例,跨 domain 共享)。
type Service struct {
	db *gorm.DB

	// 单一锁保护 cache+exp+specs:并发量低、操作短,简单优于精细分离。
	mu    sync.RWMutex
	cache map[string]string // key = "<category>.<key>" → value
	exp   time.Time
	specs map[string]Spec

	// reloadMu 防 cache 过期时多 goroutine 同时查 DB(简易 singleflight)
	reloadMu sync.Mutex
}

// NewService 构造 Service。
func NewService(db *gorm.DB) *Service {
	return &Service{
		db:    db,
		cache: map[string]string{},
		specs: map[string]Spec{},
	}
}

// RegisterDefaults 在 server 启动期注册所有已知配置项。
//
// 行为:
//   - 已存在(category, key) 的 DB 记录:保留原值,只更新 description
//   - 不存在的:插入默认值
//
// 这样新版本加新配置项时,部署升级自动补默认值;用户改过的不被覆盖。
func (s *Service) RegisterDefaults(specs []Spec) error {
	s.mu.Lock()
	for _, sp := range specs {
		s.specs[specKey(sp.Category, sp.Key)] = sp
	}
	s.mu.Unlock()

	for _, sp := range specs {
		var row Setting
		err := s.db.Where("category = ? AND setting_key = ?", sp.Category, sp.Key).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := s.db.Create(&Setting{
				Category:     sp.Category,
				SettingKey:   sp.Key,
				SettingValue: sp.Default,
				Description:  sp.Description,
			}).Error; err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		// 已存在:只刷新 description
		if row.Description != sp.Description {
			if err := s.db.Model(&Setting{}).Where("id = ?", row.ID).
				Update("description", sp.Description).Error; err != nil {
				return err
			}
		}
	}
	s.Invalidate()
	return nil
}

// RegisteredSpecs 返回当前已注册的全部配置项,按 (category, key) 稳定排序。
//
// 与 AllSpecs() 区别:AllSpecs 是 systemsettings 包内的静态清单(general/security/publish/embedder);
// 各业务域(billing/metric 等)在启动期通过 RegisterDefaults 另行注册。admin 设置页用本方法,
// 才能把这些"按域注册"的项也一并展示与编辑。
func (s *Service) RegisteredSpecs() []Spec {
	s.mu.RLock()
	out := make([]Spec, 0, len(s.specs))
	for _, sp := range s.specs {
		out = append(out, sp)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// SpecsByCategory 列出当前注册的配置项(按 category 分组),给前端表单用。
func (s *Service) SpecsByCategory() map[string][]Spec {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string][]Spec{}
	for _, sp := range s.specs {
		out[sp.Category] = append(out[sp.Category], sp)
	}
	return out
}

// Get 取一项原始字符串值。若 cache 失效则全量 reload。
//
// 未注册的 key 返回 "",不算错误。
func (s *Service) Get(category, key string) string {
	s.ensureCache()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cache[specKey(category, key)]
}

// spec 安全取 spec(读 specs map 加 RLock)。
func (s *Service) spec(category, key string) (Spec, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sp, ok := s.specs[specKey(category, key)]
	return sp, ok
}

// SpecFor 导出取某项配置的 spec 元信息(供 handler 判断是否敏感等)。未注册返回 false。
func (s *Service) SpecFor(category, key string) (Spec, bool) {
	return s.spec(category, key)
}

// Int 取 int 值,失败用 spec.Default 兜底,再失败返 0。
func (s *Service) Int(category, key string) int {
	v := s.Get(category, key)
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
		return n
	}
	if sp, ok := s.spec(category, key); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(sp.Default)); err == nil {
			return n
		}
	}
	return 0
}

// Bool 取 bool 值,失败用 spec.Default 兜底,再失败返 false。
//
// 接受字符串:true/1/yes/on(不分大小写)算 true,其它算 false。
func (s *Service) Bool(category, key string) bool {
	v := s.Get(category, key)
	if isTruthy(v) {
		return true
	}
	if v == "" {
		if sp, ok := s.spec(category, key); ok {
			return isTruthy(sp.Default)
		}
	}
	return false
}

// String 取 string 值,空时用 spec.Default。
func (s *Service) String(category, key string) string {
	v := s.Get(category, key)
	if v != "" {
		return v
	}
	if sp, ok := s.spec(category, key); ok {
		return sp.Default
	}
	return ""
}

// Set 修改一项配置。立即写库 + 失效本进程 cache。
//
// 多实例部署时其它 server 进程会在 5s 后自然读到新值(cache 过期)。
func (s *Service) Set(category, key, value string) error {
	res := s.db.Model(&Setting{}).
		Where("category = ? AND setting_key = ?", category, key).
		Updates(map[string]any{
			"setting_value": value,
			"updated_at":    time.Now(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// 不存在则 insert
		if err := s.db.Create(&Setting{
			Category:     category,
			SettingKey:   key,
			SettingValue: value,
		}).Error; err != nil {
			return err
		}
	}
	s.Invalidate()
	return nil
}

// SetBatch 批量设置(给前端"保存全部"用)。同事务。
func (s *Service) SetBatch(items map[string]string) error {
	// items 的 key 形如 "<category>.<setting_key>"
	if len(items) == 0 {
		return nil
	}
	tx := s.db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	for k, v := range items {
		category, key, ok := strings.Cut(k, ".")
		if !ok {
			tx.Rollback()
			return errors.New("invalid key format,expect <category>.<setting_key>: " + k)
		}
		res := tx.Model(&Setting{}).
			Where("category = ? AND setting_key = ?", category, key).
			Updates(map[string]any{"setting_value": v, "updated_at": time.Now()})
		if res.Error != nil {
			tx.Rollback()
			return res.Error
		}
		if res.RowsAffected == 0 {
			if err := tx.Create(&Setting{Category: category, SettingKey: key, SettingValue: v}).Error; err != nil {
				tx.Rollback()
				return err
			}
		}
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	s.Invalidate()
	return nil
}

// List 列出所有(给 admin UI / Spec 合并用)。
func (s *Service) List() ([]Setting, error) {
	var rows []Setting
	if err := s.db.Order("category ASC, setting_key ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// Invalidate 立即清缓存,下次 Get 触发 reload。
func (s *Service) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache = map[string]string{}
	s.exp = time.Time{}
}

// ensureCache 保证 cache 有效;过期则 reload 整个表(条数很少,几十条以内)。
//
// reloadMu 简易 singleflight:cache 过期瞬间 N 个 goroutine 并发到这里,
// 只让第一个去查 DB,其它等;第一个填好 cache 后其它会通过 fresh 检查直接返回。
func (s *Service) ensureCache() {
	s.mu.RLock()
	fresh := time.Now().Before(s.exp)
	s.mu.RUnlock()
	if fresh {
		return
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	// 拿到锁后再 double-check:可能前面有 goroutine 已经 reload 完成
	s.mu.RLock()
	fresh = time.Now().Before(s.exp)
	s.mu.RUnlock()
	if fresh {
		return
	}
	rows, err := s.List()
	if err != nil {
		return // 读 DB 失败时保持旧 cache,避免雪崩
	}
	s.mu.Lock()
	s.cache = make(map[string]string, len(rows))
	for _, r := range rows {
		s.cache[specKey(r.Category, r.SettingKey)] = r.SettingValue
	}
	s.exp = time.Now().Add(5 * time.Second)
	s.mu.Unlock()
}

func specKey(category, key string) string { return category + "." + key }

func isTruthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on", "y", "t":
		return true
	}
	return false
}
