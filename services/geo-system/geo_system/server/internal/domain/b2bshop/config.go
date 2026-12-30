package b2bshop

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Service struct {
	db     *gorm.DB
	cipher *crypto.Cipher
	wallet *wallet.Service
	http   *http.Client
	authMu sync.Mutex
}

func NewService(db *gorm.DB, cipher *crypto.Cipher, balances *wallet.Service) *Service {
	return &Service{db: db, cipher: cipher, wallet: balances, http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func validURL(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
		return false
	}
	return parsed.Scheme == "https" || parsed.Scheme == "http" && (parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1" || parsed.Hostname() == "localhost")
}

func (svc *Service) Config() (ProviderConfig, error) {
	var config ProviderConfig
	err := svc.db.First(&config, 1).Error
	config.HasPassword = config.PasswordCipher != ""
	return config, err
}

func flag(value int) bool { return value == 0 || value == 1 }

var updateLock = clause.Locking{Strength: "UPDATE"}

func (svc *Service) SaveConfig(body json.RawMessage) error {
	return svc.db.Transaction(func(tx *gorm.DB) error {
		var config ProviderConfig
		if err := tx.Clauses(updateLock).First(&config, 1).Error; err != nil {
			return err
		}
		input := struct {
			ProviderConfig
			Password string `json:"password"`
		}{ProviderConfig: config}
		if json.Unmarshal(body, &input) != nil {
			return ErrInvalid
		}
		next := input.ProviderConfig
		next.BaseURL = strings.TrimRight(strings.TrimSpace(next.BaseURL), "/")
		next.ChannelID = strings.TrimSpace(next.ChannelID)
		next.Username = strings.TrimSpace(next.Username)
		if !validURL(next.BaseURL) || !flag(next.GlobalEnabled) || !flag(next.DirectPortalVisible) || min(next.CostOpenCents, next.CostNewsCents, next.AgentOpenCents, next.AgentNewsCents, next.DirectOpenCents, next.DirectNewsCents) < 0 {
			return ErrInvalid
		}
		if input.Password != "" {
			if svc.cipher == nil {
				return ErrCredentials
			}
			encrypted, err := svc.cipher.Encrypt([]byte(input.Password))
			if err != nil {
				return err
			}
			next.PasswordCipher = encrypted
		}
		if next.ChannelID != config.ChannelID || next.Username != config.Username || next.PasswordCipher != config.PasswordCipher || next.BaseURL != config.BaseURL {
			next.TokenCache = ""
			next.TokenExpiresAt = nil
			if err := tx.Where("1 = 1").Delete(&DictCache{}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&config).Select("*").Omit("id").Updates(&next).Error
	})
}

func effective(value *int64, fallback int64) int64 {
	if value == nil {
		return fallback
	}
	return *value
}

func (agent *AgentConfig) price(config ProviderConfig) AgentPrices {
	agent.EffectiveAgentOpenCents = effective(agent.OverrideAgentOpenCents, config.AgentOpenCents)
	agent.EffectiveAgentNewsCents = effective(agent.OverrideAgentNewsCents, config.AgentNewsCents)
	open := max(agent.EffectiveAgentOpenCents, effective(agent.CustomerOpenCents, 0))
	news := max(agent.EffectiveAgentNewsCents, effective(agent.CustomerNewsCents, 0))
	agent.CustomerOpenCents = &open
	agent.CustomerNewsCents = &news
	return AgentPrices{GlobalEnabled: config.GlobalEnabled, PlatformAgentEnabled: agent.PlatformAgentEnabled, PortalVisible: agent.PortalVisible, AgentOpenCents: agent.EffectiveAgentOpenCents, AgentNewsCents: agent.EffectiveAgentNewsCents, CustomerOpenCents: open, CustomerNewsCents: news}
}

func defaultAgent(id int64) AgentConfig {
	return AgentConfig{AgentTenantID: id, PlatformAgentEnabled: 1, PortalVisible: 1}
}

func loadAgent(db *gorm.DB, id int64) (AgentConfig, error) {
	agent := defaultAgent(id)
	err := db.Where("agent_tenant_id = ?", id).Limit(1).Find(&agent).Error
	return agent, err
}

func (svc *Service) Agents() ([]AgentConfig, error) {
	config, err := svc.Config()
	if err != nil {
		return nil, err
	}
	var orgs []tenant.Organization
	if err := svc.db.Select("id", "name").Where("org_type = ?", "agent").Order("id").Find(&orgs).Error; err != nil {
		return nil, err
	}
	var saved []AgentConfig
	if err := svc.db.Find(&saved).Error; err != nil {
		return nil, err
	}
	indexed := make(map[int64]AgentConfig, len(saved))
	for _, agent := range saved {
		indexed[agent.AgentTenantID] = agent
	}
	result := make([]AgentConfig, 0, len(orgs))
	for _, org := range orgs {
		agent, ok := indexed[org.ID]
		if !ok {
			agent = defaultAgent(org.ID)
		}
		agent.AgentName = org.Name
		agent.price(config)
		result = append(result, agent)
	}
	return result, nil
}

func (svc *Service) Agent(id int64) (AgentPrices, error) {
	config, err := svc.Config()
	if err != nil {
		return AgentPrices{}, err
	}
	agent, err := loadAgent(svc.db, id)
	return agent.price(config), err
}

func (svc *Service) SaveAgent(id int64, body json.RawMessage, platform bool) error {
	if id <= 0 {
		return ErrInvalid
	}
	return svc.db.Transaction(func(tx *gorm.DB) error {
		var config ProviderConfig
		if err := tx.Clauses(updateLock).First(&config, 1).Error; err != nil {
			return err
		}
		var org tenant.Organization
		if err := tx.Select("id").Where("org_type = ?", "agent").First(&org, id).Error; err != nil {
			return err
		}
		agent, err := loadAgent(tx, id)
		if err != nil {
			return err
		}
		input := defaultAgent(id)
		input.PlatformAgentEnabled = agent.PlatformAgentEnabled
		input.PortalVisible = agent.PortalVisible
		if platform {
			input.OverrideAgentOpenCents = agent.OverrideAgentOpenCents
			input.OverrideAgentNewsCents = agent.OverrideAgentNewsCents
		}
		if json.Unmarshal(body, &input) != nil {
			return ErrInvalid
		}
		if platform {
			if !flag(input.PlatformAgentEnabled) || min(effective(input.OverrideAgentOpenCents, 0), effective(input.OverrideAgentNewsCents, 0)) < 0 {
				return ErrInvalid
			}
			agent.PlatformAgentEnabled = input.PlatformAgentEnabled
			agent.OverrideAgentOpenCents = input.OverrideAgentOpenCents
			agent.OverrideAgentNewsCents = input.OverrideAgentNewsCents
		} else {
			if !flag(input.PortalVisible) || input.CustomerNewsCents == nil || input.CustomerOpenCents == nil {
				return ErrInvalid
			}
			prices := agent.price(config)
			if *input.CustomerOpenCents < prices.AgentOpenCents || *input.CustomerNewsCents < prices.AgentNewsCents {
				return ErrPrice
			}
			agent.PortalVisible = input.PortalVisible
			agent.CustomerOpenCents = input.CustomerOpenCents
			agent.CustomerNewsCents = input.CustomerNewsCents
		}
		return tx.Save(&agent).Error
	})
}

type quote struct {
	enabled                                                bool
	agentID                                                int64
	open, news, openCost, newsCost, openMargin, newsMargin int64
}

func tenantQuote(db *gorm.DB, tenantID int64, lock bool) (quote, error) {
	var org tenant.Organization
	var config ProviderConfig
	query := db.Select("parent_agent_id").Where("id = ? AND org_type = ?", tenantID, "enterprise")
	if lock {
		query = query.Clauses(updateLock)
	}
	if err := query.First(&org).Error; err != nil {
		return quote{}, err
	}
	if err := db.First(&config, 1).Error; err != nil {
		return quote{}, err
	}
	result := quote{
		enabled: config.GlobalEnabled == 1 && config.DirectPortalVisible == 1,
		open:    config.DirectOpenCents, news: config.DirectNewsCents,
		openCost: config.CostOpenCents, newsCost: config.CostNewsCents, agentID: org.ParentAgentID,
	}
	if org.ParentAgentID > 0 {
		agent, err := loadAgent(db, org.ParentAgentID)
		if err != nil {
			return quote{}, err
		}
		prices := agent.price(config)
		result.enabled = config.GlobalEnabled == 1 && prices.PlatformAgentEnabled == 1 && prices.PortalVisible == 1
		result.open, result.news = prices.CustomerOpenCents, prices.CustomerNewsCents
		result.openMargin, result.newsMargin = result.open-prices.AgentOpenCents, result.news-prices.AgentNewsCents
	}
	return result, nil
}

func (svc *Service) IsPortalVisible(tenantID int64) bool {
	prices, err := tenantQuote(svc.db, tenantID, false)
	return err == nil && prices.enabled
}
