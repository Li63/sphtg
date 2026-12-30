package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/articleshortvideo"
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/node"
)

const videoBridgePrefix = "/api/v1/internal/video-bridge"

var videoExternalKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9:_-]{8,80}$`)

type videoQuote struct {
	ID               int64 `gorm:"primaryKey"`
	ExternalKey      string
	TenantID         int64
	UserID           int64
	VideoJobID       *int64
	CreditsPerSecond int64
	DurationMS       int64
	ChargedSeconds   int64
	ChargedCredits   int64
	Status           string
	CreatedAt        time.Time
	SettledAt        *time.Time
}

func (videoQuote) TableName() string { return "video_workbench_quotes" }

type videoBridgeUser struct {
	ID              int64      `json:"user_id"`
	TenantID        int64      `json:"tenant_id"`
	Email           string     `json:"email"`
	Username        string     `json:"username"`
	DisplayName     string     `json:"display_name"`
	PasswordHash    string     `json:"password_hash"`
	Status          int8       `json:"-"`
	SessionVersion  uint64     `json:"session_version"`
	OrgStatus       int8       `json:"-"`
	MigrationStatus string     `json:"-"`
	DeletedAt       *time.Time `json:"-"`
	OrgDeletedAt    *time.Time `json:"-"`
	Active          bool       `json:"active" gorm:"-"`
}

func (a *App) videoBridgeSecret() string {
	return strings.TrimSpace(os.Getenv("GEO_VIDEO_BRIDGE_SECRET"))
}

func (a *App) videoBridgeEnabled() bool {
	return !node.IsNode() && a.cfg.Node.Mode != "node" && a.videoBridgeSecret() != "" && strings.TrimSpace(os.Getenv("GEO_VIDEO_WORKBENCH_URL")) != ""
}

func (a *App) videoBridgeAuthorize(c *gin.Context) bool {
	secret := a.videoBridgeSecret()
	authorization := c.GetHeader("Authorization")
	provided := ""
	if strings.HasPrefix(authorization, "Bearer ") {
		provided = strings.TrimPrefix(authorization, "Bearer ")
	}
	if secret == "" || len(provided) != len(secret) || subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) != 1 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return false
	}
	return true
}

func (a *App) registerVideoBridgeRoutes(r *gin.Engine) {
	if !a.videoBridgeEnabled() {
		return
	}
	g := r.Group(videoBridgePrefix)
	g.Use(func(c *gin.Context) { a.videoBridgeAuthorize(c) })
	g.GET("/accounts/:id/state", a.videoBridgeAccountState)
	g.GET("/accounts/:id/short-video-scripts", a.videoBridgeListScripts)
	g.GET("/accounts/:id/short-video-scripts/:articleID", a.videoBridgeGetScript)
	g.POST("/quotes", a.videoBridgeQuote)
	g.POST("/settlements", a.videoBridgeSettle)
}

func (a *App) directVideoUser(id int64) (videoBridgeUser, error) {
	var u videoBridgeUser
	err := a.db.Raw(`SELECT u.id, u.tenant_id, u.email, u.username, u.display_name, u.password_hash,
		u.status, u.session_version, u.deleted_at, o.status AS org_status,
		o.migration_status, o.deleted_at AS org_deleted_at
		FROM users u JOIN organizations o ON o.id = u.tenant_id
		WHERE u.id = ? AND u.role IN ('org_admin','org_user') AND o.org_type = 'enterprise'
		AND o.parent_agent_id = 0`, id).Scan(&u).Error
	if err != nil {
		return u, err
	}
	if u.ID == 0 {
		return u, gorm.ErrRecordNotFound
	}
	u.Active = u.Status == 1 && u.OrgStatus == 1 && u.MigrationStatus != "migrated" && u.DeletedAt == nil && u.OrgDeletedAt == nil
	return u, nil
}

func (a *App) videoBridgeAccountState(c *gin.Context) {
	var id int64
	if _, err := fmt.Sscan(c.Param("id"), &id); err != nil || id <= 0 {
		c.JSON(400, gin.H{"error": "invalid user"})
		return
	}
	u, err := a.directVideoUser(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		} else {
			a.log.Error("video account state query failed", zap.Int64("user_id", id), zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "account state unavailable"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"user_id": u.ID, "tenant_id": u.TenantID, "active": u.Active, "session_version": u.SessionVersion})
}

func (a *App) videoBridgeScriptOwner(c *gin.Context) (int64, int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user"})
		return 0, 0, false
	}
	u, err := a.directVideoUser(id)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "account state unavailable"})
		return 0, 0, false
	}
	if err != nil || !u.Active {
		c.JSON(http.StatusForbidden, gin.H{"error": "account unavailable"})
		return 0, 0, false
	}
	if a.articleShortVideoSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "scripts unavailable"})
		return 0, 0, false
	}
	return u.TenantID, u.ID, true
}

func (a *App) videoBridgeListScripts(c *gin.Context) {
	tenantID, userID, ok := a.videoBridgeScriptOwner(c)
	if !ok {
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	keyword := strings.TrimSpace(c.Query("keyword"))
	if len([]rune(keyword)) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "keyword too long"})
		return
	}
	rows, total, err := a.articleShortVideoSvc.ListForWorkbench(tenantID, userID, keyword, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "scripts unavailable"})
		return
	}
	if rows == nil {
		rows = []articleshortvideo.WorkbenchListItem{}
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

func (a *App) videoBridgeGetScript(c *gin.Context) {
	tenantID, userID, ok := a.videoBridgeScriptOwner(c)
	if !ok {
		return
	}
	articleID, err := strconv.ParseInt(c.Param("articleID"), 10, 64)
	if err != nil || articleID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid article"})
		return
	}
	row, err := a.articleShortVideoSvc.GetForWorkbench(tenantID, userID, articleID)
	if errors.Is(err, articleshortvideo.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "script unavailable"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "script unavailable"})
		return
	}
	c.JSON(http.StatusOK, row)
}

type videoQuoteRequest struct {
	ExternalKey string `json:"external_key"`
	TenantID    int64  `json:"tenant_id"`
	UserID      int64  `json:"user_id"`
}

func (a *App) videoBridgeQuote(c *gin.Context) {
	var req videoQuoteRequest
	if c.ShouldBindJSON(&req) != nil || !videoExternalKeyPattern.MatchString(req.ExternalKey) {
		c.JSON(400, gin.H{"error": "invalid quote"})
		return
	}
	u, err := a.directVideoUser(req.UserID)
	if err != nil || !u.Active || u.TenantID != req.TenantID {
		c.JSON(http.StatusForbidden, gin.H{"error": "account unavailable"})
		return
	}
	var quote videoQuote
	err = a.db.Where("external_key = ?", req.ExternalKey).First(&quote).Error
	if err == nil {
		if quote.TenantID != req.TenantID || quote.UserID != req.UserID {
			c.JSON(http.StatusConflict, gin.H{"error": "quote key conflict"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"external_key": quote.ExternalKey, "credits_per_second": quote.CreditsPerSecond})
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(500, gin.H{"error": "quote lookup failed"})
		return
	}
	rate := int64(a.settingsSvc.Int(credit.SettingsCategory, credit.KeyVideoCreditsPerSecond))
	if rate <= 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "video price is not configured"})
		return
	}
	credits, err := a.creditSvc.Get(req.TenantID)
	if err != nil {
		c.JSON(500, gin.H{"error": "credit lookup failed"})
		return
	}
	if credits <= 0 {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "credit balance must be positive"})
		return
	}
	quote = videoQuote{ExternalKey: req.ExternalKey, TenantID: req.TenantID, UserID: req.UserID, CreditsPerSecond: rate, Status: "quoted"}
	if err := a.db.Create(&quote).Error; err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "quote creation failed"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"external_key": quote.ExternalKey, "credits_per_second": quote.CreditsPerSecond})
}

type videoSettlementRequest struct {
	ExternalKey string `json:"external_key"`
	VideoJobID  int64  `json:"video_job_id"`
	DurationMS  int64  `json:"duration_ms"`
}

func videoCharge(durationMS, rate int64) (seconds, amount int64, err error) {
	if durationMS <= 0 || rate <= 0 {
		return 0, 0, errors.New("invalid video duration or price")
	}
	seconds = durationMS / 1000
	if durationMS%1000 != 0 {
		seconds++
	}
	if seconds > math.MaxInt64/rate {
		return 0, 0, errors.New("video charge overflow")
	}
	return seconds, seconds * rate, nil
}

func (a *App) videoBridgeSettle(c *gin.Context) {
	var req videoSettlementRequest
	if c.ShouldBindJSON(&req) != nil || !videoExternalKeyPattern.MatchString(req.ExternalKey) || req.VideoJobID <= 0 || req.DurationMS <= 0 {
		c.JSON(400, gin.H{"error": "invalid settlement"})
		return
	}
	var result videoQuote
	err := a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("external_key = ?", req.ExternalKey).First(&result).Error; err != nil {
			return err
		}
		if result.Status == "settled" {
			if result.DurationMS != req.DurationMS || result.VideoJobID == nil || *result.VideoJobID != req.VideoJobID {
				return errors.New("settlement conflict")
			}
			return nil
		}
		if result.VideoJobID != nil && *result.VideoJobID != req.VideoJobID {
			return errors.New("settlement conflict")
		}
		seconds, amount, err := videoCharge(req.DurationMS, result.CreditsPerSecond)
		if err != nil {
			return err
		}
		res := tx.Model(&credit.Balance{}).Where("tenant_id = ?", result.TenantID).Updates(map[string]any{
			"credits": gorm.Expr("credits - ?", amount), "version": gorm.Expr("version + 1"),
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("credit account missing")
		}
		var balance credit.Balance
		if err := tx.Where("tenant_id = ?", result.TenantID).First(&balance).Error; err != nil {
			return err
		}
		if err := tx.Create(&credit.Transaction{TenantID: result.TenantID, Delta: -amount, CreditsAfter: balance.Credits,
			BizType: credit.BizConsumeVideo, RefType: "video_workbench", RefID: req.VideoJobID, OperatorID: result.UserID,
			Memo: fmt.Sprintf("短视频任务 %d：%d 秒 × %d 算力/秒", req.VideoJobID, seconds, result.CreditsPerSecond)}).Error; err != nil {
			return err
		}
		now := time.Now()
		if err := tx.Model(&result).Updates(map[string]any{"video_job_id": req.VideoJobID, "duration_ms": req.DurationMS, "charged_seconds": seconds, "charged_credits": amount, "status": "settled", "settled_at": now}).Error; err != nil {
			return err
		}
		result.VideoJobID, result.DurationMS, result.ChargedSeconds, result.ChargedCredits, result.Status = &req.VideoJobID, req.DurationMS, seconds, amount, "settled"
		return nil
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(404, gin.H{"error": "quote not found"})
		} else if err.Error() == "settlement conflict" {
			c.JSON(409, gin.H{"error": err.Error()})
		} else {
			a.log.Error("video settlement failed", zap.Error(err))
			c.JSON(500, gin.H{"error": "settlement failed"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"external_key": result.ExternalKey, "charged_seconds": result.ChargedSeconds, "charged_credits": result.ChargedCredits})
}

// Account events contain only a user id. The worker always reads the current row,
// so an old event cannot overwrite a newer password or status.
func (a *App) enqueueVideoAccountTx(tx *gorm.DB, userID int64) error {
	if !a.videoBridgeEnabled() {
		return nil
	}
	return tx.Exec("INSERT INTO video_workbench_account_events(user_id) VALUES (?)", userID).Error
}

func (a *App) deliverVideoAccount(ctx context.Context, userID int64) error {
	a.videoAccountSendMu.Lock()
	defer a.videoAccountSendMu.Unlock()
	u, err := a.directVideoUser(userID)
	tombstone := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !tombstone {
		return err
	}
	var body []byte
	method := http.MethodDelete
	if !tombstone {
		method = http.MethodPut
		body, err = json.Marshal(u)
		if err != nil {
			return err
		}
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("GEO_VIDEO_WORKBENCH_URL")), "/")
	req, err := http.NewRequestWithContext(ctx, method, base+"/api/internal/geo/accounts/"+fmt.Sprint(userID), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.videoBridgeSecret())
	if !tombstone {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("account sync: %s %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	return nil
}

func (a *App) syncVideoAccounts(ctx context.Context) {
	if !a.videoBridgeEnabled() {
		return
	}
	var ids []int64
	if err := a.db.WithContext(ctx).Raw(`SELECT id FROM users`).Scan(&ids).Error; err != nil {
		a.log.Error("video account reconciliation query failed", zap.Error(err))
		return
	}
	failed := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if err := a.deliverVideoAccount(ctx, id); err != nil {
			failed++
			a.log.Warn("video account reconciliation failed", zap.Int64("user_id", id), zap.Error(err))
		}
	}
	if failed > 0 {
		a.log.Error("video account reconciliation incomplete", zap.Int("failed", failed), zap.Int("total", len(ids)))
	}
}

func (a *App) drainVideoAccountEvents(ctx context.Context) {
	var events []struct {
		ID       int64
		UserID   int64
		Attempts int
	}
	if err := a.db.WithContext(ctx).Table("video_workbench_account_events").Select("id,user_id,attempts").
		Where("delivered_at IS NULL AND next_attempt_at <= ?", time.Now()).
		Order("next_attempt_at,id").Limit(100).Scan(&events).Error; err != nil {
		a.log.Error("video account outbox query failed", zap.Error(err))
		return
	}
	for _, event := range events {
		if ctx.Err() != nil {
			return
		}
		if err := a.deliverVideoAccount(ctx, event.UserID); err != nil {
			message := []rune(err.Error())
			if len(message) > 500 {
				message = message[:500]
			}
			if updateErr := a.db.WithContext(ctx).Table("video_workbench_account_events").Where("id = ?", event.ID).
				Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "next_attempt_at": time.Now().Add(videoAccountRetryDelay(event.Attempts)), "last_error": string(message)}).Error; updateErr != nil {
				a.log.Error("video account sync failure record failed", zap.Int64("event_id", event.ID), zap.Int64("user_id", event.UserID), zap.Error(updateErr))
			}
			if event.Attempts >= 2 {
				a.log.Error("video account sync repeatedly failed", zap.Int64("event_id", event.ID), zap.Int64("user_id", event.UserID), zap.Int("attempts", event.Attempts+1), zap.Error(err))
			} else {
				a.log.Warn("video account sync failed", zap.Int64("event_id", event.ID), zap.Int64("user_id", event.UserID), zap.Error(err))
			}
		} else {
			if updateErr := a.db.WithContext(ctx).Table("video_workbench_account_events").Where("id = ?", event.ID).Update("delivered_at", time.Now()).Error; updateErr != nil {
				a.log.Error("video account sync delivery record failed", zap.Int64("event_id", event.ID), zap.Int64("user_id", event.UserID), zap.Error(updateErr))
			}
		}
	}
}

func videoAccountRetryDelay(attempts int) time.Duration {
	if attempts < 0 {
		attempts = 0
	}
	if attempts > 5 {
		attempts = 5
	}
	delay := time.Duration(1<<attempts) * 30 * time.Second
	if delay > 15*time.Minute {
		return 15 * time.Minute
	}
	return delay
}
