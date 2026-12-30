package selfmedia

import (
	"errors"
	"slices"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

var ErrOnlinePublishNotAllowed = errors.New("当前仅支持桌面客户端发布")

type onlineDisabledError string

func (reason onlineDisabledError) Error() string { return string(reason) }
func (reason onlineDisabledError) Unwrap() error { return ErrOnlinePublishNotAllowed }

type OnlinePublishPolicy struct {
	Allowed          bool
	RestrictedToPool bool
	AllowedProxyIDs  []int64
	Reason           string
}

func (s *Service) OnlinePublishPolicy(tenantID int64) (OnlinePublishPolicy, error) {
	if tenantID == 0 {
		return OnlinePublishPolicy{Allowed: true}, nil
	}
	pool := s.proxies
	if pool == nil {
		if s.db == nil {
			return OnlinePublishPolicy{}, errors.New("无法读取企业代理配置")
		}
		pool = proxy.NewService(s.db, nil)
	}
	ids, err := pool.TenantAllowedProxyIDs(tenantID)
	if errors.Is(err, proxy.ErrAgentPoolDisabled) || errors.Is(err, proxy.ErrAgentPoolEmpty) {
		return OnlinePublishPolicy{RestrictedToPool: true, Reason: err.Error()}, nil
	}
	if err != nil {
		return OnlinePublishPolicy{}, err
	}
	return OnlinePublishPolicy{Allowed: true, RestrictedToPool: ids != nil, AllowedProxyIDs: ids}, nil
}

func (policy OnlinePublishPolicy) permits(id int64) bool {
	return policy.Allowed && (!policy.RestrictedToPool || slices.Contains(policy.AllowedProxyIDs, id))
}

func (s *Service) requireOnline(tenantID int64) error {
	return s.checkOnlineRoute(tenantID, nil)
}

func (s *Service) requireOnlineTx(tx *gorm.DB, tenantID int64) error {
	if tenantID == 0 {
		return nil
	}
	pool := s.proxies
	if pool == nil {
		if tx == nil {
			return errors.New("无法读取企业代理配置")
		}
		pool = proxy.NewService(tx, nil)
	}
	_, err := pool.TenantAllowedProxyIDsTx(tx, tenantID)
	if errors.Is(err, proxy.ErrAgentPoolDisabled) || errors.Is(err, proxy.ErrAgentPoolEmpty) {
		return onlineDisabledError(err.Error())
	}
	return err
}

// CheckOnlineRoute validates that the tenant is currently permitted to run
// online browser operations and that any locked proxy ID remains assigned and healthy.
func (s *Service) CheckOnlineRoute(tenantID int64, lockedProxyID *int64) error {
	policy, err := s.OnlinePublishPolicy(tenantID)
	if err != nil {
		return err
	}
	if !policy.Allowed {
		return onlineDisabledError(policy.Reason)
	}
	if lockedProxyID != nil && policy.RestrictedToPool {
		if !policy.permits(*lockedProxyID) {
			return onlineDisabledError("当前出口已不在所属代理商可用代理 IP 池内，本次操作已停止")
		}
		pool := s.proxies
		if pool == nil && s.db != nil {
			pool = proxy.NewService(s.db, nil)
		}
		if pool != nil {
			usable, err := pool.IsProxyUsable(*lockedProxyID, time.Now())
			if err != nil {
				return err
			}
			if !usable {
				return onlineDisabledError("当前出口代理已失效或不可用，本次操作已停止")
			}
		}
	}
	return nil
}

func (s *Service) checkOnlineRoute(tenantID int64, lockedProxyID *int64) error {
	policy, err := s.OnlinePublishPolicy(tenantID)
	if err != nil {
		return err
	}
	if !policy.Allowed {
		return onlineDisabledError(policy.Reason)
	}
	if lockedProxyID != nil && !policy.permits(*lockedProxyID) {
		return onlineDisabledError("当前出口已不在所属代理商可用代理 IP 池内，本次发布已停止")
	}
	return nil
}

func (s *Service) verifyFinalSubmitProxyTx(tx *gorm.DB, tenantID, lockedProxyID int64, now time.Time) error {
	if tenantID == 0 {
		return nil
	}
	pool := s.proxies
	if pool == nil {
		if tx == nil {
			return nil
		}
		pool = proxy.NewService(tx, nil)
	}
	err := pool.VerifyTenantProxyTx(tx, tenantID, lockedProxyID, now)
	if errors.Is(err, proxy.ErrAgentPoolDisabled) || errors.Is(err, proxy.ErrAgentPoolEmpty) || errors.Is(err, proxy.ErrProxyUnavailable) {
		return onlineDisabledError(err.Error())
	}
	return err
}

func (s *Service) admitPendingOnline(rec publish.Record, cache map[int64]error) bool {
	if RecordHasFinalSubmitEvidence(rec) {
		return false
	}
	err, found := cache[rec.TenantID]
	if !found {
		err = s.requireOnline(rec.TenantID)
		if cache != nil {
			cache[rec.TenantID] = err
		}
	}
	if err == nil {
		return true
	}
	if errors.Is(err, ErrOnlinePublishNotAllowed) {
		err = s.db.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND execution_channel = ? AND final_submit_started_at IS NULL", rec.ID, rec.TenantID, publish.StatusPending, publish.ExecutionOnline).
			Where("platform_post_id = '' AND published_url = '' AND published_at IS NULL").
			Updates(map[string]any{"status": publish.StatusFailed, "error_code": "online_publish_disabled", "error_message": err.Error(), "current_step": "线上发布已停用", "updated_at": time.Now()}).Error
	}
	if err != nil && s.log != nil {
		s.log.Warn("selfmedia online admission failed", zap.Int64("record", rec.ID), zap.Error(err))
	}
	return false
}
