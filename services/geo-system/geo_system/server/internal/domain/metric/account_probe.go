package metric

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/pkg/wecombot"
)

const (
	OperatorAccountProbeCron = "0 10 * * 1-5"
	probeAskTimeout          = 4 * time.Minute
	probeJobTimeout          = 6 * time.Minute
	probeLeaseTTL            = 8 * time.Minute
	probeStaleAfter          = 9 * time.Minute
	probeNotifyStale         = 2 * time.Minute
	probeAccountBatch        = 50
	probeLeaseNote           = "工作日询问巡检中"
)

type accountProbe struct {
	ID              int64     `gorm:"primaryKey"`
	AccountID       int64     `gorm:"not null"`
	TenantID        int64     `gorm:"not null"`
	ProbeDate       time.Time `gorm:"type:date;not null"`
	PlatformCode    string    `gorm:"not null"`
	PlatformName    string    `gorm:"not null"`
	AccountName     string    `gorm:"not null"`
	LoginName       string    `gorm:"not null"`
	Question        string    `gorm:"not null"`
	ExpectedAnswer  string    `gorm:"not null"`
	Status          string    `gorm:"not null"`
	FailureReason   string    `gorm:"not null"`
	NotifyAttempts  int       `gorm:"not null"`
	NotifyClaimedAt *time.Time
	NextNotifyAt    *time.Time
	NotifiedAt      *time.Time
	NotifyError     string `gorm:"not null"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (accountProbe) TableName() string { return "metric_account_probes" }

type probeQuestion struct{ text, answer string }

var probeQuestions = []probeQuestion{
	{"你好，帮我核对一个日常统计：上午整理了 17 份资料，下午又补充了 26 份，合在一起一共是多少份？直接回复最终阿拉伯数字即可。", "43"},
	{"请问一箱办公用品原来有 28 件，新采购入库 14 件后总数是多少？只需回答阿拉伯数字。", "42"},
	{"帮我口算一下：一共准备了 36 份会议手册，发出去 9 份后还剩几份？只回答阿拉伯数字就行。", "27"},
	{"日常排班核对：每天安排 8 个人值班，连续 7 天累计是多少人次？请直接给出阿拉伯数字结果。", "56"},
	{"麻烦算一下：把 63 份样品平均分装到 9 个盒子里，每个盒子放几份？只用阿拉伯数字回答。", "7"},
}

var probeNumbers = regexp.MustCompile(`[0-9]+`)

var (
	errProbeInvalidAnswer = errors.New("回答为空、不正确或无法验证")
	errProbeCredentials   = errors.New("账号凭据不存在或无法解密")
	errProbeRule          = errors.New("平台询问规则不可用")
	errProbeRandom        = errors.New("随机问题生成失败")
)

func chooseProbeQuestion() (probeQuestion, error) {
	n, err := cryptorand.Int(cryptorand.Reader, big.NewInt(int64(len(probeQuestions))))
	if err != nil {
		return probeQuestion{}, err
	}
	return probeQuestions[n.Int64()], nil
}

func answerMatchesProbe(response, expected string) bool {
	text := strings.TrimSpace(response)
	if text == "" || len(text) > 4000 || prober.IsRateLimitText(text) {
		return false
	}
	for _, phrase := range []string{"无法回答", "不能回答", "无法处理", "请先登录", "登录后", "验证码", "稍后再试", "抱歉"} {
		if strings.Contains(text, phrase) {
			return false
		}
	}
	numbers := probeNumbers.FindAllString(text, -1)
	return len(numbers) > 0 && numbers[len(numbers)-1] == expected
}

func probeBeijingDate(now time.Time) time.Time {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// ValidateAccountProbeWebhookURL accepts only a WeCom bot endpoint. The
// safehttp client also rejects DNS rebinding to private addresses at dial time.
func ValidateAccountProbeWebhookURL(raw string) error {
	return wecombot.ValidateURL(raw)
}

func probeFailureReason(err error) string {
	if err == nil {
		return "回答不正确或无法验证"
	}
	switch {
	case errors.Is(err, ErrAccountBusy), errors.Is(err, ErrAccountManualBrowsing):
		return "账号正在执行监测或被手动占用"
	case errors.Is(err, prober.ErrLoginRequired):
		return "账号登录已失效"
	case errors.Is(err, prober.ErrAccountBanned):
		return "账号已被平台封禁"
	case errors.Is(err, prober.ErrCaptcha):
		return "平台要求验证码"
	case errors.Is(err, prober.ErrRateLimit):
		return "平台限流"
	case errors.Is(err, context.DeadlineExceeded):
		return "询问超时"
	case errors.Is(err, context.Canceled):
		return "询问中断"
	case errors.Is(err, errProbeInvalidAnswer):
		return "回答为空、不正确或无法验证"
	case errors.Is(err, errProbeCredentials):
		return "账号凭据不存在或无法解密"
	case errors.Is(err, errProbeRule):
		return "平台询问规则不可用"
	case errors.Is(err, errProbeRandom):
		return "随机问题生成失败"
	case errors.Is(err, ErrProxyUnavailable):
		return "账号网络出口不可用"
	case errors.Is(err, prober.ErrPlatformDown):
		return "平台暂不可用"
	case errors.Is(err, prober.ErrUnknown):
		return "平台询问结果不明"
	default:
		return "平台询问执行异常"
	}
}

func (s *Scheduler) probeReady() bool {
	return s != nil && s.repo != nil && s.svc != nil && s.tenants != nil && s.settings != nil &&
		s.settings.Bool(settingsCategory, KeyAccountProbeEnabled) &&
		ValidateAccountProbeWebhookURL(s.settings.String(settingsCategory, KeyAccountProbeWebhookURL)) == nil
}

// RunOperatorAccountProbeSweep is registered on the Beijing-time cron. Every
// account is claimed in the database before touching its external platform.
func (s *Scheduler) RunOperatorAccountProbeSweep(parent context.Context) error {
	if !s.probeReady() {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() {
		select {
		case <-s.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	probeDate := probeBeijingDate(time.Now())
	operatorID, err := s.tenants.FindOperatorOrgID()
	if err != nil {
		return err
	}
	_, codes, err := s.svc.metricPlatformCodeSet(ctx)
	if err != nil {
		return err
	}
	if len(codes) == 0 {
		return nil
	}
	platformNames := map[string]string{}
	if available, listErr := s.probers.ListPlatforms(ctx); listErr == nil {
		for _, p := range available {
			platformNames[p.Code] = p.Name
		}
	}
	var afterID int64
	for {
		var accounts []platformaccount.Account
		err := s.repo.DB().WithContext(ctx).Model(&platformaccount.Account{}).
			Where("tenant_id = ? AND is_public_pool = 0 AND id > ? AND platform_code IN ?", operatorID, afterID, codes).
			Order("id ASC").Limit(probeAccountBatch).Find(&accounts).Error
		if err != nil {
			return err
		}
		if len(accounts) == 0 {
			return nil
		}
		var wg sync.WaitGroup
		sem := make(chan struct{}, 2)
		cancelled := false
		for i := range accounts {
			acc := accounts[i]
			afterID = acc.ID
			select {
			case <-ctx.Done():
				cancelled = true
			case sem <- struct{}{}:
			}
			if cancelled {
				break
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				s.runOperatorAccountProbe(ctx, operatorID, probeDate, platformNames[acc.PlatformCode], &acc)
			}()
		}
		wg.Wait()
		if cancelled {
			return ctx.Err()
		}
		if len(accounts) < probeAccountBatch {
			return nil
		}
	}
}

func (s *Scheduler) runOperatorAccountProbe(parent context.Context, operatorID int64, probeDate time.Time, platformName string, acc *platformaccount.Account) {
	question, err := chooseProbeQuestion()
	randomErr := err
	if err != nil {
		s.log.Error("account probe random source failed", zap.Error(err))
		question = probeQuestions[0]
	}
	now := time.Now()
	run := accountProbe{
		AccountID: acc.ID, TenantID: operatorID, ProbeDate: probeDate,
		PlatformCode: acc.PlatformCode, PlatformName: platformName, AccountName: acc.AccountName,
		LoginName: platformaccount.MetricLoginIdentifier(acc.LoginName),
		Question:  question.text, ExpectedAnswer: question.answer,
		Status: "running", CreatedAt: now, UpdatedAt: now,
	}
	result := s.repo.DB().WithContext(parent).Clauses(clause.OnConflict{DoNothing: true}).Create(&run)
	if result.Error != nil {
		s.log.Error("account probe claim failed", zap.Int64("account", acc.ID), zap.Error(result.Error))
		return
	}
	if result.RowsAffected == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parent, probeJobTimeout)
	defer cancel()
	if randomErr != nil {
		err = errProbeRandom
	} else if s.probeAskOverride != nil {
		err = s.probeAskOverride(ctx, operatorID, acc.ID, question)
	} else {
		// 生产巡检去规律化:避免整点同一毫秒多账号同步开页发问触发平台批量探测风控。
		if n, jerr := cryptorand.Int(cryptorand.Reader, big.NewInt(6000)); jerr == nil && n.Int64() > 0 {
			jitterTimer := time.NewTimer(time.Duration(1000+n.Int64()) * time.Millisecond)
			select {
			case <-ctx.Done():
				jitterTimer.Stop()
				err = ctx.Err()
			case <-jitterTimer.C:
			}
		}
		if err == nil {
			err = s.askOperatorAccountProbe(ctx, operatorID, acc.ID, question)
		}
	}
	status, reason := "success", ""
	if err != nil {
		status, reason = "failed", probeFailureReason(err)
	}
	if dbErr := s.repo.DB().WithContext(context.Background()).Model(&accountProbe{}).Where("id = ? AND status = 'running'", run.ID).
		Updates(map[string]any{"status": status, "failure_reason": reason, "updated_at": time.Now()}).Error; dbErr != nil {
		s.log.Error("account probe finalization failed", zap.Int64("probe", run.ID), zap.Error(dbErr))
		return
	}
	if status == "failed" {
		s.notifyAccountProbe(context.Background(), run.ID)
	}
}

func (s *Scheduler) askOperatorAccountProbe(ctx context.Context, operatorID, accountID int64, question probeQuestion) (err error) {
	lease, err := s.svc.acquireOperatorMetricAccountMaintenanceLeaseWithTTL(ctx, operatorID, accountID, probeLeaseTTL, probeLeaseNote)
	if err != nil {
		return err
	}
	defer func() {
		if finishErr := s.svc.finishOperatorMetricAccountMaintenanceLease(operatorID, lease.ID, err == nil); finishErr != nil && err == nil {
			err = finishErr
		}
	}()
	acc, bundle, err := s.accountsSvc.GetWithCookies(operatorID, accountID)
	if err != nil {
		return fmt.Errorf("%w: %v", errProbeCredentials, err)
	}
	if !platformaccount.MetricCredentialPresent(bundle) {
		return errProbeCredentials
	}
	p, err := s.probers.Get(ctx, acc.PlatformCode)
	if err != nil {
		return fmt.Errorf("%w: %v", errProbeRule, err)
	}
	engine, _, _, err := s.engineFor(&Task{TenantID: operatorID, EvalKind: EvalKindUnbranded}, &Query{PlatformCode: acc.PlatformCode}, p)
	if err != nil {
		return err
	}
	_, proxyURL, err := s.svc.resolveCredentialExecutionRoute(acc)
	if err != nil {
		return err
	}
	pAcc := &platform.Account{ID: acc.ID, TenantID: acc.TenantID, PlatformCode: acc.PlatformCode,
		AccountName: acc.AccountName, LoginName: acc.LoginName, Cookies: *bundle}
	if len(acc.ExtraConfig) > 0 {
		_ = json.Unmarshal(acc.ExtraConfig, &pAcc.ExtraConfig)
	}
	result, askErr := engine.Ask(ctx, prober.AskInput{
		Question: question.text, Account: pAcc, ProxyURL: proxyURL, Timeout: probeAskTimeout,
		CredentialVersion: acc.CredentialVersion,
		CaptchaVisionURL:  s.captchaVisionURL, CaptchaSolveURL: s.captchaSolveURL,
	})
	if askErr != nil {
		if errors.Is(askErr, prober.ErrLoginRequired) {
			_ = s.accountsSvc.MarkHealth(operatorID, accountID, platformaccount.StatusExpired, "工作日询问巡检确认登录失效")
		}
		if errors.Is(askErr, prober.ErrAccountBanned) {
			_ = s.accountsSvc.MarkHealth(operatorID, accountID, platformaccount.StatusBanned, "工作日询问巡检确认账号封禁")
		}
		return askErr
	}
	if result.RefreshedBundle != nil && s.accountsSvc != nil {
		_, _ = s.accountsSvc.RefreshMetricSessionBundle(acc.ID, acc.CredentialVersion, acc.MetricRefreshRevision, *result.RefreshedBundle)
	}
	if !answerMatchesProbe(result.ResponseText, question.answer) {
		return errProbeInvalidAnswer
	}
	return nil
}

// RecoverOperatorAccountProbes never resends a question. It only finalizes
// abandoned records and retries notification delivery.
func (s *Scheduler) RecoverOperatorAccountProbes(ctx context.Context) error {
	if s == nil || s.repo == nil {
		return nil
	}
	cutoff := time.Now().Add(-probeStaleAfter)
	if err := s.repo.DB().WithContext(ctx).Model(&accountProbe{}).
		Where("status = 'running' AND created_at < ?", cutoff).
		Updates(map[string]any{"status": "failed", "failure_reason": "服务中断或询问超时，未取得可验证回答", "updated_at": time.Now()}).Error; err != nil {
		return err
	}
	if err := s.repo.DB().WithContext(ctx).Model(&LoginSession{}).
		Where("phase = ? AND note = ? AND status IN ? AND expires_at < ?", loginPhaseOperatorAccountMaintenance,
			probeLeaseNote, []string{LoginStatusWaiting, LoginStatusScanned}, time.Now()).
		Updates(map[string]any{"status": LoginStatusFailed, "note": "询问巡检中断", "updated_at": time.Now()}).Error; err != nil {
		return err
	}
	if !s.probeReady() {
		return nil
	}
	var pending []accountProbe
	if err := s.repo.DB().WithContext(ctx).Where("status = 'failed' AND notified_at IS NULL AND (next_notify_at IS NULL OR next_notify_at <= ?)", time.Now()).
		Where("notify_claimed_at IS NULL OR notify_claimed_at < ?", time.Now().Add(-probeNotifyStale)).
		Order("id ASC").Limit(50).Find(&pending).Error; err != nil {
		return err
	}
	for _, run := range pending {
		s.notifyAccountProbe(ctx, run.ID)
	}
	return nil
}

func (s *Scheduler) notifyAccountProbe(ctx context.Context, id int64) {
	if !s.probeReady() {
		return
	}
	now := time.Now()
	claim := s.repo.DB().WithContext(ctx).Model(&accountProbe{}).
		Where("id = ? AND status = 'failed' AND notified_at IS NULL AND (notify_claimed_at IS NULL OR notify_claimed_at < ?)", id, now.Add(-probeNotifyStale)).
		Update("notify_claimed_at", now)
	if claim.Error != nil || claim.RowsAffected == 0 {
		return
	}
	var run accountProbe
	if err := s.repo.DB().WithContext(ctx).First(&run, id).Error; err != nil {
		return
	}
	webhookURL := s.settings.String(settingsCategory, KeyAccountProbeWebhookURL)
	err := sendAccountProbeWebhook(ctx, webhookURL, run)
	updates := map[string]any{"notify_claimed_at": nil, "notify_attempts": run.NotifyAttempts + 1, "updated_at": time.Now()}
	if err == nil {
		updates["notified_at"] = time.Now()
		updates["notify_error"] = ""
	} else {
		backoff := time.Minute << min(run.NotifyAttempts, 6)
		updates["next_notify_at"] = time.Now().Add(backoff)
		updates["notify_error"] = err.Error()
		s.log.Warn("account probe webhook delivery failed", zap.Int64("probe", id), zap.Error(err))
	}
	if dbErr := s.repo.DB().WithContext(context.Background()).Model(&accountProbe{}).Where("id = ?", id).Updates(updates).Error; dbErr != nil {
		s.log.Error("account probe notification state failed", zap.Int64("probe", id), zap.Error(dbErr))
	}
}

func accountProbeMessage(run accountProbe) string {
	platformName := strings.TrimSpace(run.PlatformName)
	if platformName == "" {
		platformName = run.PlatformCode
	}
	if platformName != run.PlatformCode {
		platformName += "（" + run.PlatformCode + "）"
	}
	name := strings.TrimSpace(run.AccountName)
	if name == "" {
		name = "未命名账号"
	}
	login := strings.TrimSpace(run.LoginName)
	if login == "" {
		login = "未记录"
	}
	name = strings.NewReplacer("\r", " ", "\n", " ").Replace(name)
	login = strings.NewReplacer("\r", " ", "\n", " ").Replace(login)
	return fmt.Sprintf("【AI 账号询问巡检失败】\n平台：%s\n账号：%s（ID %d）\n登录标识：%s\n时间：%s\n原因：%s",
		platformName, name, run.AccountID, login,
		run.CreatedAt.In(probeBeijingDate(run.CreatedAt).Location()).Format("2006-01-02 15:04"), run.FailureReason)
}

func sendAccountProbeWebhook(ctx context.Context, rawURL string, run accountProbe) error {
	if err := ValidateAccountProbeWebhookURL(rawURL); err != nil {
		return err
	}
	client := wecombot.NewClient()
	return sendAccountProbeWebhookRequest(ctx, client, rawURL, run)
}

func sendAccountProbeWebhookRequest(ctx context.Context, client *http.Client, rawURL string, run accountProbe) error {
	return wecombot.Post(ctx, client, rawURL, "text", accountProbeMessage(run))
}

// AttachLatestAccountProbes extends only the admin account list projection.
func (s *Service) AttachLatestAccountProbes(ctx context.Context, rows []platformaccount.Account) error {
	if len(rows) == 0 {
		return nil
	}
	operator, err := s.isCentralOperatorTenant(rows[0].TenantID)
	if err != nil || !operator {
		return err
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var probes []accountProbe
	err = s.repo.DB().WithContext(ctx).Model(&accountProbe{}).
		Where("id IN (SELECT MAX(id) FROM metric_account_probes WHERE account_id IN ? GROUP BY account_id)", ids).
		Find(&probes).Error
	if err != nil {
		return err
	}
	byID := make(map[int64]accountProbe, len(probes))
	for _, p := range probes {
		byID[p.AccountID] = p
	}
	for i := range rows {
		if p, ok := byID[rows[i].ID]; ok {
			rows[i].LastProbe = &platformaccount.AnswerProbeInfo{Status: p.Status, FailureReason: p.FailureReason, CheckedAt: p.UpdatedAt}
		}
	}
	return nil
}
