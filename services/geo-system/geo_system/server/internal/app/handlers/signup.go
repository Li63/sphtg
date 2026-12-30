// signup.go portal 自注册接口。
//
// 受 security.allow_self_signup 系统设置开关控制。关闭时返回 403。
// 行为:
//  1. 校验邮箱格式 + 密码长度 >= settings.security.password_min_length
//  2. 同事务建 organization + org_admin user
//  3. 给新企业一段默认试用期(取 settings general.trial_days,兜底 90 天)
package handlers

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// SignupHandler 企业自注册。
type SignupHandler struct {
	DB                 *gorm.DB
	EnqueueAccountSync func(tx *gorm.DB, userID int64) error
	Settings           *systemsettings.Service
	Credit             *credit.Service  // 可空:非空时给自助注册的新企业赠送默认算力值
	Pricing            *pricing.Service // 可空:节点模式据此走代理自费赠送(预扣池),并判定 IsNodeMode
	// NodeAgentID 可空:仅 node 模式注入,返回本节点所属代理 id。节点上自助注册的企业据此锚定归属代理
	// (否则被当超管直客,加价/分账错),并据其「新客自费赠送」设置发迎新礼。
	NodeAgentID func() int64
	Log         *zap.Logger // 可空:迎新礼 best-effort 失败时记 warn(便于排查节点自费赠送未到账)
	// SeedDefaultKnowledge 可空:自助注册建企业(commit 成功)后,异步为新企业插入默认知识库模板。
	// 由 app 注入 App.seedDefaultKnowledgeForTenant(其内部异步 best-effort);nil 时跳过,不影响注册。
	SeedDefaultKnowledge func(tenantID int64)
}

// SignupReq 自注册请求体。
type SignupReq struct {
	OrgName     string `json:"org_name" binding:"required,min=2,max=120"`
	DisplayName string `json:"display_name"`
	Industry    string `json:"industry"`
	Username    string `json:"username" binding:"required,min=3,max=40"`
	Email       string `json:"email" binding:"required,email"`
	Password    string `json:"password" binding:"required"`
}

// SignupStatus GET /api/v1/public/signup/status —— 前端先调,确认是否开放自注册。
func (h *SignupHandler) SignupStatus(c *gin.Context) {
	enabled := h.Settings.Bool(systemsettings.CatSecurity, systemsettings.KeyAllowSelfSignup)
	c.JSON(http.StatusOK, gin.H{
		"enabled":          enabled,
		"password_min_len": h.Settings.Int(systemsettings.CatSecurity, systemsettings.KeyPasswordMinLen),
	})
}

// Signup POST /api/v1/public/signup —— 真正注册接口。
func (h *SignupHandler) Signup(c *gin.Context) {
	if !h.Settings.Bool(systemsettings.CatSecurity, systemsettings.KeyAllowSelfSignup) {
		c.JSON(http.StatusForbidden, gin.H{
			"error": "self signup disabled",
			"code":  "signup_disabled",
		})
		return
	}

	var req SignupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	minLen := h.Settings.Int(systemsettings.CatSecurity, systemsettings.KeyPasswordMinLen)
	if minLen < 6 {
		minLen = 6 // 安全下限,不允许 admin 改到 < 6
	}
	if len(req.Password) < minLen {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "password too short",
			"code":  "password_too_short",
			"min":   minLen,
		})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	username := strings.TrimSpace(req.Username)
	orgName := strings.TrimSpace(req.OrgName)

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), 12)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 预检活跃行重复(现有 DB 唯一约束对活跃行不生效,这里给前端友好提示)。
	// 自注册同事务直接建 org+user,绕过 user.Service.Create,故在此单独预检。
	var emailCnt int64
	if err := h.DB.Model(&user.User{}).Where("email = ?", email).Count(&emailCnt).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if emailCnt > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该邮箱已被使用", "code": "duplicate_email"})
		return
	}
	var orgCnt int64
	if err := h.DB.Model(&tenant.Organization{}).Where("name = ?", orgName).Count(&orgCnt).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if orgCnt > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该企业名称已被使用", "code": "duplicate_org_name"})
		return
	}

	now := time.Now()
	// 默认试用期天数取自系统设置 general.trial_days(与超管/代理建企业一致);兜底 90 天。
	trialDays := h.Settings.Int(systemsettings.CatGeneral, systemsettings.KeyTrialDays)
	if trialDays <= 0 {
		trialDays = 90
	}
	expires := now.AddDate(0, 0, trialDays)

	tx := h.DB.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return
	}

	// 1. 建组织
	org := &tenant.Organization{
		Name:             orgName,
		DisplayName:      strings.TrimSpace(req.DisplayName),
		Industry:         strings.TrimSpace(req.Industry),
		OrgType:          "enterprise",
		Status:           1,
		CertStatus:       "unverified",
		ServicePlan:      "trial",
		ServiceStartedAt: &now,
		ServiceExpiresAt: &expires,
	}
	// 节点模式:自助注册的企业归属本节点所属代理(否则被当超管直客,加价/分账错;
	// 且节点迎新礼要走该代理的预扣池,客户须 parent_agent_id>0 才能被 NodeGrantToCustomer 充值)。
	if h.NodeAgentID != nil {
		if aid := h.NodeAgentID(); aid > 0 {
			org.ParentAgentID = aid
		}
	}
	if err := tx.Create(org).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusBadRequest, gin.H{"error": "create org: " + err.Error()})
		return
	}

	// 2. 建首个 org_admin
	u := &user.User{
		TenantID:     org.ID,
		Username:     username,
		Email:        email,
		PasswordHash: string(hash),
		Role:         string(jwt.RoleOrgAdmin),
		DisplayName:  username,
		Status:       1,
	}
	if err := tx.Create(u).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusBadRequest, gin.H{"error": "create user: " + err.Error()})
		return
	}
	if h.EnqueueAccountSync != nil {
		if err := h.EnqueueAccountSync(tx, u.ID); err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": "account sync event failed"})
			return
		}
	}

	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 新企业迎新礼:节点=该节点代理自费赠送(预扣池;未开则不发,不本地铸平台币);中心=平台赠送。
	// 统一口径见 applyWelcomeGift。best-effort,失败不影响注册成功(operatorID=0:自助注册无操作人)。
	applyWelcomeGift(org, 0, h.Credit, h.Pricing, h.NodeAgentID, h.Log)

	// 新企业自动插入默认知识库模板(7 份白标 {{占位符}});异步 best-effort,不影响注册成功。
	if h.SeedDefaultKnowledge != nil {
		h.SeedDefaultKnowledge(org.ID)
	}

	c.JSON(http.StatusOK, gin.H{
		"ok":                 true,
		"organization_id":    org.ID,
		"user_id":            u.ID,
		"service_expires_at": expires,
		"message":            "注册成功,可用刚才填的邮箱密码登录",
	})
}
