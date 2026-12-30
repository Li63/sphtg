package customsite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm/clause"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Stable IDs in a reserved range travel through existing batch and automation site_ids.
// They are never stored as enterprise connections. Keep existing IDs stable when adding categories.
type PlatformCategory struct {
	ID   int64  `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

const platformBase int64 = 8000000000000

var categories = []PlatformCategory{
	{platformBase, "", "智能匹配"},
	{platformBase + 1, "it-tech", "IT科技"},
	{platformBase + 2, "finance", "财经金融"},
	{platformBase + 3, "news", "新闻资讯"},
	{platformBase + 4, "healthcare", "健康医疗"},
	{platformBase + 5, "auto", "汽车行业"},
	{platformBase + 6, "overseas-education", "留学教育"},
	{platformBase + 7, "home-improvement", "家装家居"},
	{platformBase + 8, "real-estate", "房产行业"},
	{platformBase + 9, "lifestyle", "生活消费"},
	{platformBase + 10, "travel-hotel", "酒店旅游"},
	{platformBase + 11, "women-fashion", "女性时尚"},
	{platformBase + 12, "games", "游戏行业"},
	{platformBase + 13, "entertainment", "娱乐行业"},
	{platformBase + 14, "culture-art", "文化艺术"},
	{platformBase + 15, "parenting", "亲子母婴"},
	{platformBase + 16, "trade-energy", "贸易能源"},
	{platformBase + 17, "food-dining", "食品餐饮"},
	{platformBase + 18, "sports", "体育运动"},
	{platformBase + 19, "blockchain", "区块链"},
	{platformBase + 20, "charity", "公益"},
	{platformBase + 21, "other", "其他"},
}

func categoryByID(id int64) (PlatformCategory, bool) {
	for _, item := range categories {
		if item.ID == id {
			return item, true
		}
	}
	return PlatformCategory{}, false
}

type PlatformOptions struct {
	Base        string `json:"base"`
	Environment string `json:"environment"`
	Secret      string `json:"secret"`
}

// Shared settings are read from a server-only file adjacent to the main configuration.
func (s *Service) LoadPlatform(configPath string) error {
	if configPath == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "city-cluster.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var o PlatformOptions
	if json.Unmarshal(data, &o) != nil {
		return errors.New("站群服务配置格式错误")
	}
	return s.SetPlatform(o)
}

func (s *Service) SetPlatform(o PlatformOptions) error {
	o.Base = strings.TrimRight(o.Base, "/")
	if _, err := s.clusterOptions(o.Base, o.Environment); err != nil {
		return err
	}
	if len(o.Secret) < 24 {
		return errors.New("站群服务凭据无效")
	}
	s.platform = &o
	return nil
}

type ClusterPreference struct {
	TenantID   int64           `gorm:"primaryKey;autoIncrement:false" json:"-"`
	CategoryID int64           `json:"category_id"`
	Sites      json.RawMessage `gorm:"type:json" json:"sites"`
}

func (ClusterPreference) TableName() string { return "geo_cluster_preferences" }

type PlatformView struct {
	Categories  []PlatformCategory `json:"categories"`
	Environment string             `json:"environment"`
	Preference  ClusterPreference  `json:"preference"`
}

func (s *Service) Platform(tenant int64) (*PlatformView, error) {
	if s.platform == nil {
		return nil, nil
	}
	pref := ClusterPreference{TenantID: tenant, Sites: json.RawMessage("[]")}
	if err := s.db.Where("tenant_id=?", tenant).Limit(1).Find(&pref).Error; err != nil {
		return nil, err
	}
	return &PlatformView{categories, s.platform.Environment, pref}, nil
}
func (s *Service) platformSite(tenant int64, item PlatformCategory) *SiteConfig {
	return &SiteConfig{ID: item.ID, Name: "城市行业站群 · " + item.Name, SiteType: TypeCluster, TenantID: tenant,
		ClusterEnvironment: s.platform.Environment, WHURL: s.platform.Base, WHFormat: "html", Enabled: 1, ImageMode: "upload", PublishStatus: "publish", platformCategory: &item}
}
func (s *Service) dispatchSite(tenant, id int64, initial bool) (*SiteConfig, error) {
	if id < platformBase {
		return s.Get(tenant, id)
	}
	item, ok := categoryByID(id)
	if !ok || s.platform == nil {
		return nil, ErrNotFound
	}
	site := s.platformSite(tenant, item)
	if initial {
		v, err := s.Platform(tenant)
		if err != nil {
			return nil, err
		}
		site.ClusterSites = v.Preference.Sites
	}
	return site, nil
}
func (s *Service) PlatformSites(ctx context.Context, tenant int64) ([]clusterChoice, error) {
	if s.platform == nil {
		return nil, ErrNotFound
	}
	site := s.platformSite(tenant, categories[0])
	client, err := s.newClusterClient(site)
	if err != nil {
		return nil, err
	}
	defer client.http.CloseIdleConnections()
	var catalog struct {
		clusterInfo
		Choices []clusterChoice
	}
	if err = client.request(ctx, "geo/sites?choices=1", "", "", nil, &catalog); err != nil {
		return nil, err
	}
	if catalog.Environment != site.ClusterEnvironment || catalog.TenantID != strconv.FormatInt(tenant, 10) || catalog.Instance == "" {
		return nil, errors.New("站群目录来源不符")
	}
	return catalog.Choices, nil
}
func (s *Service) SetPreference(ctx context.Context, tenant, id int64, keys []string) error {
	if s.platform == nil {
		return ErrNotFound
	}
	if _, ok := categoryByID(id); !ok && id != 0 {
		return errors.New("网站分类无效")
	}
	if len(keys) > 6237 {
		return errors.New("站点过多")
	}
	if len(keys) > 0 {
		choices, err := s.PlatformSites(ctx, tenant)
		if err != nil {
			return err
		}
		allowed := map[string]bool{}
		for _, c := range choices {
			allowed[c.Value] = true
		}
		for _, key := range keys {
			if !allowed[key] {
				return fmt.Errorf("站点无效或重复")
			}
			delete(allowed, key)
		}
	} else {
		keys = []string{}
	}
	data, _ := json.Marshal(keys)
	return s.db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}}, DoUpdates: clause.AssignmentColumns([]string{"category_id", "sites"})}).Create(&ClusterPreference{tenant, id, data}).Error
}

func validateTargets(ids []int64) error {
	ids = dedupIDs(ids)
	for _, id := range ids {
		if id >= platformBase && len(ids) > 1 {
			return errors.New("每篇文章只能选择一个站群分类，不能与其他网站同时发布")
		}
	}
	return nil
}
