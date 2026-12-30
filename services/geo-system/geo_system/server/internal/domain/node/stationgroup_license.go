package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

var (
	ErrStationGroupDisabled            = errors.New("node: station group license disabled")
	ErrStationGroupFingerprintMismatch = errors.New("node: station group fingerprint mismatch")
)

// StationGroupGrant 是签发到 web_group 节点的授权边界。
type StationGroupGrant struct {
	Enabled       bool
	Domains       []string
	InstanceQuota int
	Fingerprint   string
}

// StationGroupVerifyResult 是 web_group 心跳所需的完整授权快照。
type StationGroupVerifyResult struct {
	Valid         bool       `json:"valid"`
	Revoked       bool       `json:"revoked"`
	OwnerID       int64      `json:"owner_id,omitempty"`
	Domains       []string   `json:"domains,omitempty"`
	InstanceQuota int        `json:"instance_quota,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Fingerprint   string     `json:"fingerprint,omitempty"`
	Reason        string     `json:"reason,omitempty"`
}

// IssueStationGroup 为代理签发只能用于 web_group 的节点授权；明文密钥只在返回对象中出现一次。
func (s *Service) IssueStationGroup(agentTenantID int64, label string, expiresAt *time.Time, grant StationGroupGrant) (*License, error) {
	if agentTenantID <= 0 {
		return nil, ErrAgentRequired
	}
	if expiresAt != nil && !time.Now().Before(*expiresAt) {
		return nil, errors.New("node: station group expiry must be in the future")
	}
	domains, err := normalizeStationGroupDomains(grant.Domains)
	if err != nil {
		return nil, err
	}
	if grant.InstanceQuota <= 0 {
		return nil, errors.New("node: station group instance quota must be positive")
	}
	fingerprint := strings.TrimSpace(grant.Fingerprint)
	if len(fingerprint) > 128 {
		return nil, errors.New("node: station group fingerprint too long")
	}
	key, err := genLicenseKey()
	if err != nil {
		return nil, err
	}
	domainJSON, err := json.Marshal(domains)
	if err != nil {
		return nil, err
	}
	lic := &License{
		LicenseKey:                hashLicenseKey(key),
		AgentTenantID:             agentTenantID,
		Label:                     strings.TrimSpace(label),
		Status:                    StatusActive,
		ExpiresAt:                 expiresAt,
		StationGroupEnabled:       true,
		StationGroupDomains:       string(domainJSON),
		StationGroupInstanceQuota: grant.InstanceQuota,
		StationGroupFingerprint:   fingerprint,
	}
	if err := s.db.Create(lic).Error; err != nil {
		return nil, err
	}
	lic.LicenseKey = key
	return lic, nil
}

// VerifyStationGroup 校验 web_group 心跳，并返回当前权威授权快照。
// 未知密钥故意与吊销/到期使用同一拒绝语义，避免泄露授权是否存在。
func (s *Service) VerifyStationGroup(licenseKey, fingerprint, ip string) (*StationGroupVerifyResult, error) {
	licenseKey = strings.TrimSpace(licenseKey)
	if licenseKey == "" {
		return rejectedStationGroup("invalid"), ErrLicenseInvalid
	}
	var lic License
	if err := s.db.Where("license_key = ?", hashLicenseKey(licenseKey)).First(&lic).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return rejectedStationGroup("invalid"), ErrLicenseInvalid
		}
		return nil, err
	}
	if lic.Status != StatusActive {
		return rejectedStationGroup("revoked"), ErrLicenseInvalid
	}
	if lic.ExpiresAt != nil && !time.Now().Before(*lic.ExpiresAt) {
		return rejectedStationGroup("expired"), ErrLicenseInvalid
	}
	if !lic.StationGroupEnabled {
		return rejectedStationGroup("disabled"), ErrStationGroupDisabled
	}
	wantFingerprint := strings.TrimSpace(lic.StationGroupFingerprint)
	if wantFingerprint != "" && wantFingerprint != strings.TrimSpace(fingerprint) {
		return rejectedStationGroup("fingerprint_mismatch"), ErrStationGroupFingerprintMismatch
	}
	domains, err := decodeStationGroupDomains(lic.StationGroupDomains)
	if err != nil || len(domains) == 0 || lic.StationGroupInstanceQuota <= 0 {
		return rejectedStationGroup("invalid_grant"), ErrStationGroupDisabled
	}
	now := time.Now()
	_ = s.db.Model(&License{}).Where("id = ?", lic.ID).Updates(map[string]any{
		"last_seen_at": &now,
		"last_seen_ip": ip,
	}).Error
	return &StationGroupVerifyResult{
		Valid:         true,
		OwnerID:       lic.AgentTenantID,
		Domains:       domains,
		InstanceQuota: lic.StationGroupInstanceQuota,
		ExpiresAt:     lic.ExpiresAt,
		Fingerprint:   wantFingerprint,
	}, nil
}

func rejectedStationGroup(reason string) *StationGroupVerifyResult {
	return &StationGroupVerifyResult{Revoked: true, Reason: reason}
}

func normalizeStationGroupDomains(domains []string) ([]string, error) {
	set := make(map[string]struct{}, len(domains))
	for _, raw := range domains {
		domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		if domain == "" {
			continue
		}
		if strings.ContainsAny(domain, "/\\:@?# ") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
			return nil, fmt.Errorf("node: invalid station group domain %q", raw)
		}
		labels := strings.Split(domain, ".")
		if len(labels) < 2 {
			return nil, fmt.Errorf("node: invalid station group domain %q", raw)
		}
		for _, label := range labels {
			if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return nil, fmt.Errorf("node: invalid station group domain %q", raw)
			}
			for _, r := range label {
				if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
					return nil, fmt.Errorf("node: invalid station group domain %q", raw)
				}
			}
		}
		set[domain] = struct{}{}
	}
	if len(set) == 0 {
		return nil, errors.New("node: station group domains required")
	}
	out := make([]string, 0, len(set))
	for domain := range set {
		out = append(out, domain)
	}
	sort.Strings(out)
	return out, nil
}

func decodeStationGroupDomains(raw string) ([]string, error) {
	var domains []string
	if err := json.Unmarshal([]byte(raw), &domains); err != nil {
		return nil, err
	}
	return normalizeStationGroupDomains(domains)
}
