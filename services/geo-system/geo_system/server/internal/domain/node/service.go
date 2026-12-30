package node

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrAgentRequired  = errors.New("node: agent tenant required")
	ErrLicenseInvalid = errors.New("node: license invalid, revoked or expired")
)

// Service 节点授权服务(中心侧)。
type Service struct {
	db  *gorm.DB
	log *zap.Logger
}

func NewService(db *gorm.DB, log *zap.Logger) *Service { return &Service{db: db, log: log} }

// Issue 为某代理签发一张授权;返回的对象含明文 LicenseKey(仅此一次)。
func (s *Service) Issue(agentTenantID int64, label string, expiresAt *time.Time) (*License, error) {
	if agentTenantID <= 0 {
		return nil, ErrAgentRequired
	}
	key, err := genLicenseKey()
	if err != nil {
		return nil, err
	}
	lic := &License{
		LicenseKey:    hashLicenseKey(key), // 只存哈希,明文不落库
		AgentTenantID: agentTenantID,
		Label:         strings.TrimSpace(label),
		Status:        StatusActive,
		ExpiresAt:     expiresAt,
	}
	if err := s.db.Create(lic).Error; err != nil {
		return nil, err
	}
	lic.LicenseKey = key // 返回明文(仅此一次,供超管转交代理)
	return lic, nil
}

// List 授权分页列表(脱敏视图)。page<=0 视为 1;pageSize<=0 或 >200 收敛到默认 20 / 上限 200。返回 (本页, 总数, err)。
func (s *Service) List(page, pageSize int) ([]LicenseView, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	var total int64
	if err := s.db.Model(&License{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []License
	if err := s.db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]LicenseView, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].View())
	}
	return out, total, nil
}

// Get 取单张授权(原始记录;LicenseKey 为哈希,不可逆)。
func (s *Service) Get(id int64) (*License, error) {
	var lic License
	if err := s.db.First(&lic, id).Error; err != nil {
		return nil, err
	}
	return &lic, nil
}

// Revoke 吊销授权(节点随即无法再向中心鉴权)。
func (s *Service) Revoke(id int64) error {
	return s.db.Model(&License{}).Where("id = ?", id).Update("status", StatusRevoked).Error
}

// DeleteRevoked 物理删除一张【已吊销】的授权(从列表移除)。仅 revoked 可删:
// active 必须先 Revoke 再删,防止误删仍在用的授权(吊销与删除分两步,语义清晰、不误伤)。
func (s *Service) DeleteRevoked(id int64) error {
	var lic License
	if err := s.db.Select("id, status").First(&lic, id).Error; err != nil {
		return err
	}
	if lic.Status != StatusRevoked {
		return errors.New("仅已吊销的授权可删除,请先吊销该授权")
	}
	return s.db.Delete(&License{}, id).Error
}

// ActiveLicenseForAgent 取该代理当前有效(active 且未过期)的授权,优先最近签发的一张。
// 供"代入代理端"判断:有有效 license 即视为 node 独立部署,据其 NodeBaseURL 跳转节点。
//
// 无任何有效授权时返回 (nil, nil)(代表"非节点部署=中心托管",非错误);
// 仅 DB 真异常时返回 error,调用方据此区分"回落中心"与"查询失败需重试"。
func (s *Service) ActiveLicenseForAgent(agentTenantID int64) (*License, error) {
	if agentTenantID <= 0 {
		return nil, nil
	}
	var lic License
	now := time.Now()
	err := s.db.Where("agent_tenant_id = ? AND status = ? AND station_group_enabled = 0", agentTenantID, StatusActive).
		Where("expires_at IS NULL OR expires_at > ?", now).
		Order("id DESC").First(&lic).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &lic, nil
}

// UpdateBaseURL 记录节点上报的公网地址(尽力而为)。
// 仅接受 http(s):// 且 host 非空的合法 URL;空串/非法值不覆盖,避免把节点自报的异常 scheme
// (javascript:/data: 等)当可信外链下发给超管浏览器(纵深防御)。
func (s *Service) UpdateBaseURL(licenseID int64, baseURL string) {
	baseURL = strings.TrimSpace(baseURL)
	if licenseID <= 0 || baseURL == "" {
		return
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return
	}
	_ = s.db.Model(&License{}).Where("id = ?", licenseID).Update("node_base_url", baseURL).Error
}

// HasActiveLicense 该代理是否仍有至少一张有效(active 且未过期)授权。
// 用于吊销后判断是否需要自动关闭其「独立部署」入口。
func (s *Service) HasActiveLicense(agentTenantID int64) (bool, error) {
	if agentTenantID <= 0 {
		return false, nil
	}
	var cnt int64
	now := time.Now()
	err := s.db.Model(&License{}).
		Where("agent_tenant_id = ? AND status = ? AND station_group_enabled = 0", agentTenantID, StatusActive).
		Where("expires_at IS NULL OR expires_at > ?", now).
		Count(&cnt).Error
	return cnt > 0, err
}

// Authenticate 校验 license_key:active 且未过期 → 返回授权;并尽力记录回连信息。
func (s *Service) Authenticate(licenseKey, ip string) (*License, error) {
	licenseKey = strings.TrimSpace(licenseKey)
	if licenseKey == "" {
		return nil, ErrLicenseInvalid
	}
	var lic License
	if err := s.db.Where("license_key = ?", hashLicenseKey(licenseKey)).First(&lic).Error; err != nil {
		return nil, ErrLicenseInvalid
	}
	if lic.Status != StatusActive || lic.StationGroupEnabled {
		return nil, ErrLicenseInvalid
	}
	if lic.ExpiresAt != nil && time.Now().After(*lic.ExpiresAt) {
		return nil, ErrLicenseInvalid
	}
	now := time.Now()
	_ = s.db.Model(&License{}).Where("id = ?", lic.ID).Updates(map[string]any{
		"last_seen_at": &now,
		"last_seen_ip": ip,
	}).Error
	return &lic, nil
}

// Touch 节点上报当前版本 + 回连信息(尽力而为,失败不阻塞)。
func (s *Service) Touch(id int64, version, ip string) {
	now := time.Now()
	updates := map[string]any{"last_seen_at": &now, "last_seen_ip": ip}
	if v := strings.TrimSpace(version); v != "" {
		updates["node_version"] = v
	}
	_ = s.db.Model(&License{}).Where("id = ?", id).Updates(updates).Error
}

// SaveReport upsert 某 license 的内容统计上报(节点周期调中心)。
func (s *Service) SaveReport(licenseID, agentTenantID int64, st ContentStats) error {
	now := time.Now()
	row := &ContentReport{
		LicenseID: licenseID, AgentTenantID: agentTenantID,
		Tenants: st.Tenants, Articles: st.Articles, KnowledgeItems: st.KnowledgeItems,
		Images: st.Images, NodeVersion: st.NodeVersion, ReportedAt: &now,
	}
	return s.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "license_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"agent_tenant_id", "tenants", "articles", "knowledge_items", "images",
			"node_version", "reported_at", "updated_at",
		}),
	}).Create(row).Error
}

// ListReports 节点内容上报分页列表(超管查阅)。返回 (本页, 总数, err)。
func (s *Service) ListReports(page, pageSize int) ([]ContentReport, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	var total int64
	if err := s.db.Model(&ContentReport{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []ContentReport
	if err := s.db.Order("reported_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// genLicenseKey 生成 32 字节随机密钥的 hex(64 字符)。
func genLicenseKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// hashLicenseKey 对授权密钥做 SHA-256(hex);库里只存哈希,DB 泄露也无法还原明文。
func hashLicenseKey(k string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(k)))
	return hex.EncodeToString(sum[:])
}
