// reconciler.go 自定义站点发布对账循环:认领 platform_code='customsite' 的 pending 记录 → HTTP 直发。
//
// 与 selfmedia(浏览器队列)/meiti(下单时同步直发+状态轮询)不同,本域是纯 HTTP 的
// pending 认领 worker:CAS(status=pending→running)抢占防重;失败按 1min/10min/1h 退避
// 重试至多 3 次,排程持久化在 record.Extra(进程重启不丢);永久错误(凭据/配置/业务拒绝)
// 立即 failed。发布成功必翻文章状态(article-published-status-flip-invariant:每个 success
// 收敛点必须 MarkPublished)。
package customsite

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

const (
	loopInterval      = 30 * time.Second
	claimBatchSize    = 20
	executeTimeout    = 4 * time.Minute // WP 多图上传可能慢;HTTP 直发再慢也不该超过这个
	staleRunningAfter = 10 * time.Minute
	// maxAttempts=4:配合下方 3 段退避跑满 1min→10min→1h 三次重试后,第 4 次仍败才终态。
	// 旧值 3 会让 retryBackoff[2](1h)永远取不到(第 3 次直接判终态),与文案「1min/10min/1h」不符。
	maxAttempts = 4
)

// retryBackoff 第 n 次失败(1-based)后的等待:1min → 10min → 1h。
var retryBackoff = []time.Duration{time.Minute, 10 * time.Minute, time.Hour}

// Start 启动后台发布循环。
func (s *Service) Start() {
	go s.loop()
	s.log.Info("customsite publish reconciler started")
}

// Shutdown 取消 rootCtx(随 app 关停)。
func (s *Service) Shutdown() {
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *Service) loop() {
	ticker := time.NewTicker(loopInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.rootCtx.Done():
			return
		case <-ticker.C:
			s.safeTick()
		}
	}
}

// safeTick 单轮认领执行的 panic 隔离:常驻 loop 不经过 HTTP Recovery 中间件,
// 任一记录处理 panic 会掀翻整个多租户进程。按 tick recover,坏记录只毁当轮,下轮照常。
func (s *Service) safeTick() {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("customsite reconcile tick panicked (recovered)", zap.Any("panic", r))
		}
	}()
	s.recoverStaleRunning()
	s.claimAndRun()
}

// claimAndRun 扫一批 pending,逐条 CAS 抢占后执行。
// 退避排程在 Extra JSON 里,认领 SQL 不解析 JSON(避免函数索引依赖),抢占前在内存判定到点与否。
func (s *Service) claimAndRun() {
	var rows []publish.Record
	if err := s.db.
		Where("platform_code = ? AND status = ?", PlatformCode, publish.StatusPending).
		Order("updated_at ASC, id ASC").Limit(claimBatchSize).Find(&rows).Error; err != nil {
		s.log.Warn("customsite claim query failed", zap.Error(err))
		return
	}
	now := time.Now()
	for _, rec := range rows {
		var ex recordExtra
		_ = json.Unmarshal(rec.Extra, &ex)
		if ex.NextRetryAt != "" {
			if t, err := time.Parse(time.RFC3339, ex.NextRetryAt); err == nil && now.Before(t) {
				continue // 退避未到点
			}
		}
		// CAS 抢占:多实例/上一轮未结束的重复扫描,只有翻到 running 的那次真正执行。
		res := s.db.Model(&publish.Record{}).
			Where("id = ? AND status = ?", rec.ID, publish.StatusPending).
			Updates(map[string]any{"status": publish.StatusRunning, "updated_at": time.Now()})
		if res.Error != nil || res.RowsAffected == 0 {
			continue
		}
		s.processOne(rec, ex)
	}
}

// processOne 执行单条并按结果落终态/退避。
func (s *Service) processOne(rec publish.Record, ex recordExtra) {
	ctx, cancel := context.WithTimeout(s.rootCtx, executeTimeout)
	defer cancel()

	outcome, err := s.executeRecord(ctx, &rec)
	now := time.Now()
	if outcome != nil && outcome.Cluster != nil {
		ex.Cluster = outcome.Cluster
		if err == nil && (ex.Cluster.Status == "queued" || ex.Cluster.Status == "running") {
			ex.NextRetryAt = now.Add(15 * time.Second).Format(time.RFC3339)
			extra, _ := json.Marshal(ex)
			s.db.Model(&publish.Record{}).Where("id = ? AND status = ?", rec.ID, publish.StatusRunning).Updates(map[string]any{
				"status": publish.StatusPending, "extra": extra, "error_code": "cluster_building", "error_message": "站群已接收，等待构建", "updated_at": now,
			})
			return
		}
	}
	// 配图门禁:插图还在异步生成 → 等待型重挂(短退避、不吃失败重试次数),
	// error_code=waiting_images 让发布记录列表能看懂"为什么还没发"。
	if errors.Is(err, errImagesNotReady) {
		ex.NextRetryAt = now.Add(2 * time.Minute).Format(time.RFC3339)
		extra, _ := json.Marshal(ex)
		s.db.Model(&publish.Record{}).
			Where("id = ? AND status = ?", rec.ID, publish.StatusRunning).
			Updates(map[string]any{
				"status":        publish.StatusPending,
				"error_code":    "waiting_images",
				"error_message": err.Error(),
				"extra":         extra,
				"updated_at":    now,
			})
		return
	}
	if err == nil {
		ex.Attempts, ex.NextRetryAt, ex.LastError = 0, "", ""
		extra, _ := json.Marshal(ex)
		if uerr := s.db.Model(&publish.Record{}).
			Where("id = ? AND status = ?", rec.ID, publish.StatusRunning).
			Updates(map[string]any{
				"status":           publish.StatusSuccess,
				"published_url":    truncate(outcome.PublishedURL, 490),
				"platform_post_id": truncate(outcome.PostID, 110),
				"published_at":     now,
				"error_code":       "",
				"error_message":    "",
				"extra":            extra,
				"updated_at":       now,
			}).Error; uerr != nil {
			s.log.Warn("customsite mark success failed", zap.Int64("record", rec.ID), zap.Error(uerr))
			return
		}
		if ex.Cluster != nil && ex.Cluster.Environment == "preview" {
			return
		}
		// 发布成功必翻文章状态(不变量);失败仅记日志,selfmedia 的 sweep 不覆盖本平台码,
		// 这里失败靠下一次同文章其它渠道 success 或人工;概率极低可接受。
		if merr := s.articles.MarkPublished(rec.TenantID, rec.ArticleID); merr != nil {
			s.log.Warn("customsite mark article published failed",
				zap.Int64("article", rec.ArticleID), zap.Error(merr))
		}
		s.log.Info("customsite published",
			zap.Int64("record", rec.ID), zap.Int64("article", rec.ArticleID), zap.Int64("site", rec.AccountID))
		return
	}

	ex.Attempts++
	ex.LastError = truncate(err.Error(), 400)
	if isPermanent(err) || ex.Attempts >= maxAttempts {
		ex.NextRetryAt = ""
		extra, _ := json.Marshal(ex)
		errCode := "publish_failed"
		if isPermanent(err) {
			errCode = "config_rejected"
		}
		s.db.Model(&publish.Record{}).
			Where("id = ? AND status = ?", rec.ID, publish.StatusRunning).
			Updates(map[string]any{
				"status":        publish.StatusFailed,
				"error_code":    errCode,
				"error_message": truncate(err.Error(), 490),
				"extra":         extra,
				"updated_at":    now,
			})
		s.log.Warn("customsite publish failed (terminal)",
			zap.Int64("record", rec.ID), zap.Int("attempts", ex.Attempts), zap.Error(err))
		return
	}
	// 可重试:翻回 pending 并排程退避;error_message 记录最近一次错误便于列表观察。
	backoff := retryBackoff[len(retryBackoff)-1]
	if ex.Attempts-1 < len(retryBackoff) {
		backoff = retryBackoff[ex.Attempts-1]
	}
	ex.NextRetryAt = now.Add(backoff).Format(time.RFC3339)
	extra, _ := json.Marshal(ex)
	s.db.Model(&publish.Record{}).
		Where("id = ? AND status = ?", rec.ID, publish.StatusRunning).
		Updates(map[string]any{
			"status":        publish.StatusPending,
			"error_code":    "retrying",
			"error_message": truncate(err.Error(), 490),
			"extra":         extra,
			"updated_at":    now,
		})
	s.log.Warn("customsite publish retry scheduled",
		zap.Int64("record", rec.ID), zap.Int("attempts", ex.Attempts),
		zap.Duration("backoff", backoff), zap.Error(err))
}

// recoverStaleRunning 进程崩溃残留的 running(HTTP 直发 4min 超时,10min 还 running 必是残尸)→ failed。
func (s *Service) recoverStaleRunning() {
	cutoff := time.Now().Add(-staleRunningAfter)
	// Cluster deliveries have a durable source ID. Resume by querying the
	// existing receipt first, including after losing a POST response.
	s.db.Model(&publish.Record{}).
		Where("platform_code = ? AND status = ? AND updated_at < ?", PlatformCode, publish.StatusRunning, cutoff).
		Where("id IN (?)", s.db.Model(&clusterDispatch{}).Select("record_id")).
		Updates(map[string]any{"status": publish.StatusPending, "updated_at": time.Now(), "error_code": "cluster_recovering", "error_message": "正在查询原站群任务"})
	res := s.db.Model(&publish.Record{}).
		Where("platform_code = ? AND status = ? AND updated_at < ?", PlatformCode, publish.StatusRunning, cutoff).
		Updates(map[string]any{
			"status":        publish.StatusFailed,
			"error_code":    "timeout",
			"error_message": "发布超时(可能服务重启),请到发布记录点「重试」",
			"updated_at":    time.Now(),
		})
	if res.RowsAffected > 0 {
		s.log.Warn("customsite recovered stale running records", zap.Int64("count", res.RowsAffected))
	}
}
