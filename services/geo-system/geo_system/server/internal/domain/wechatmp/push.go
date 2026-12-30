package wechatmp

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// push.go · 微信公众号主动推送(重构后)。
//
// 推送主路径(pushToTenant):
//
//	业务事件 → ResolveForTenant(tenantID) 得【上级代理/中心号】
//	         → wechat_push_rules 取该事件规则(enabled + 已审核 template_id)
//	         → 企业偏好未关闭该类(wechat_tenant_prefs)
//	         → 该号上"绑定到本企业的运营关注者"(is_operator=1, bound_tenant_id=tenantID)
//	         → 模板消息 + 跳转 portal 页链接
//
// 微信限制:主动推送只能用【模板消息】(认证服务号 + 后台已审核 template_id),且不能直接推 PDF/长文
// → 统一「模板消息 + 跳转链接」。
//
// 模板复用(省审核):8 类事件复用 2~3 个通用模板,代理/中心只需在微信后台申请少量模板:
//
//	T1 业务进度通知   first / keyword1=事项 / keyword2=对象 / keyword3=结果 / remark
//	   → article_generated / selfmedia_result / media_square_status / publish_batch_done / automation_done / metric_report
//	T2 数据与风险告警  first / keyword1=品牌 / keyword2=任务 / keyword3=评分 / remark
//	   → metric_alarm
//	T3 运营学堂上新   first / keyword1=标题 / keyword2=分类 / keyword3=时间 / remark
//	   → school_new
//
// 字段名按通用约定;规则只存 template_id,字段映射在代码内(真号联调时按实际模板微调)。

// ── 推送主路径 ───────────────────────────────────────────────────────────────

// pushToTenant 给某企业的运营关注者(在其上级号上)发某类事件的模板消息。
// best-effort:无号/非服务号/无 token/规则关闭/企业偏好关闭/无关注者一律静默返回,绝不影响业务主流程。
func (s *Service) pushToTenant(ctx context.Context, tenantID int64, eventType, path string, vars map[string]string) {
	a, _ := s.ResolveForTenant(tenantID) // 上级代理/中心号(白标隔离;代理未配则 nil)
	if a == nil || a.AccountType != AccountService || a.AppSecretCipher == "" {
		return
	}
	rule, _ := s.GetPushRule(a.ID, eventType)
	if rule == nil || rule.Enabled != 1 || strings.TrimSpace(rule.TemplateID) == "" {
		return
	}
	if s.tenantPrefDisabled(tenantID, eventType) {
		return
	}
	token, err := s.getAccessToken(ctx, a)
	if err != nil {
		return
	}
	// 白标:跳转域名按租户归属解析(代理已验证自有域名优先,回落中心域),避免深链泄漏中心主域(deep-review M-3)。
	jumpURL := s.jumpURLForTenant(tenantID, path)
	data := s.renderData(rule, eventType, vars) // 自定义 field_map 或内置默认 + 变量替换
	s.sendTemplateToBoundOperators(ctx, token, a.ID, tenantID, rule.TemplateID, jumpURL, data)
}

// sendTemplateToBoundOperators 给"绑定到某企业、在某号上的运营关注者"逐个发模板消息(分页,无上限丢失)。
func (s *Service) sendTemplateToBoundOperators(ctx context.Context, token string, mpAccountID, tenantID int64, templateID, jumpURL string, data map[string]templateData) {
	const batch = 200
	var lastID int64
	for {
		if ctx.Err() != nil { // 30s 看门狗到点即止,不再翻页空转(deep-review L-7)
			return
		}
		var followers []Follower
		err := s.db.WithContext(ctx).Where("mp_account_id = ? AND bound_tenant_id = ? AND subscribed = 1 AND is_operator = 1 AND id > ?",
			mpAccountID, tenantID, lastID).Order("id ASC").Limit(batch).Find(&followers).Error
		if err != nil || len(followers) == 0 {
			return
		}
		for _, f := range followers {
			_ = sendTemplateMessage(ctx, token, f.OpenID, templateID, jumpURL, data)
			lastID = f.ID
		}
		if len(followers) < batch {
			return
		}
	}
}

// ── 业务事件推送(供各域经 WechatNotifier 调用;签名与 metric/batchpublish 接口一致) ──

// NotifyReportReady AI 测评报告生成完成 → 推送(T1)。
func (s *Service) NotifyReportReady(ctx context.Context, tenantID int64, brandName, taskName string, score int, reportPath string) {
	s.pushToTenant(ctx, tenantID, EventMetricReport, reportPath, map[string]string{
		"brandName": orDash(brandName), "taskName": orDash(taskName),
		"score": strconv.Itoa(score), "time": nowBeijing(),
	})
}

// NotifyScoreAlarm AI 可见度评分告警 → 推送(T2)。阈值取规则 threshold_int(>0 时评分<阈值告警;<=0 时仅评分<=0 告警)。
func (s *Service) NotifyScoreAlarm(ctx context.Context, tenantID int64, brandName, taskName string, score int, reportPath string) {
	a, _ := s.ResolveForTenant(tenantID)
	if a == nil {
		return
	}
	rule, _ := s.GetPushRule(a.ID, EventMetricAlarm)
	if rule == nil || rule.Enabled != 1 || strings.TrimSpace(rule.TemplateID) == "" {
		return
	}
	threshold := rule.ThresholdInt
	trigger := (threshold <= 0 && score <= 0) || (threshold > 0 && score < threshold)
	if !trigger {
		return
	}
	// 阈值已在上面判过,这里直接走主路径(主路径会再查一次规则/偏好,可接受;保证偏好一致生效)。
	s.pushToTenant(ctx, tenantID, EventMetricAlarm, reportPath, map[string]string{
		"brandName": orDash(brandName), "taskName": orDash(taskName),
		"score": strconv.Itoa(score), "time": nowBeijing(),
	})
}

// NotifyBatchPublishDone 批量自动发布整批完成 → 推送(T1)。
func (s *Service) NotifyBatchPublishDone(ctx context.Context, tenantID int64, total, success, failed int, listPath string) {
	s.pushToTenant(ctx, tenantID, EventPublishBatchDone, listPath, map[string]string{
		"total": strconv.Itoa(total), "success": strconv.Itoa(success),
		"failed": strconv.Itoa(failed), "time": nowBeijing(),
	})
}

// NotifyArticleGenerated 文章生成成功 → 推送(T1)。
func (s *Service) NotifyArticleGenerated(ctx context.Context, tenantID int64, title, kind, articlePath string) {
	s.pushToTenant(ctx, tenantID, EventArticleGenerated, articlePath, map[string]string{
		"kind": orDash(kind), "title": orDash(title), "time": nowBeijing(),
	})
}

// NotifySelfMediaResult 自媒体单平台发文结果 → 推送(T1)。ok=true 成功 / false 失败。
func (s *Service) NotifySelfMediaResult(ctx context.Context, tenantID int64, platform, title string, ok bool, listPath string) {
	result := "发布成功"
	if !ok {
		result = "发布失败"
	}
	s.pushToTenant(ctx, tenantID, EventSelfmediaResult, listPath, map[string]string{
		"platform": orDash(platform), "title": orDash(title), "result": result, "time": nowBeijing(),
	})
}

// NotifyMediaSquareStatus 媒体广场订单状态变化(已安排/已发布/已退稿)→ 推送(T1)。
func (s *Service) NotifyMediaSquareStatus(ctx context.Context, tenantID int64, title, platform, statusText, listPath string) {
	s.pushToTenant(ctx, tenantID, EventMediaSquareStatus, listPath, map[string]string{
		"platform": orDash(platform), "title": orDash(title),
		"statusText": orDash(statusText), "time": nowBeijing(),
	})
}

// NotifyAutomationDone 自动任务本次执行完成(已生成文章并提交渠道;发布结果另由媒体/自媒体事件回流)→ 推送(T1)。
func (s *Service) NotifyAutomationDone(ctx context.Context, tenantID int64, taskName, articleTitle, path string) {
	s.pushToTenant(ctx, tenantID, EventAutomationDone, path, map[string]string{
		"taskName": orDash(taskName), "articleTitle": orDash(articleTitle), "time": nowBeijing(),
	})
}

// NotifySchoolNewForOwner 运营学堂上新 → 广播给某号下全部运营关注者(尊重各企业偏好)(T3)。
// ownerType=platform(agentTenantID 忽略)/ agent(agentTenantID=代理 id)。
func (s *Service) NotifySchoolNewForOwner(ctx context.Context, ownerType string, agentTenantID int64, title, category, path string) {
	a, _ := s.GetByOwner(ownerType, agentTenantID)
	if a == nil || a.Enabled != 1 || a.AccountType != AccountService || a.AppSecretCipher == "" {
		return
	}
	rule, _ := s.GetPushRule(a.ID, EventSchoolNew)
	if rule == nil || rule.Enabled != 1 || strings.TrimSpace(rule.TemplateID) == "" {
		return
	}
	token, err := s.getAccessToken(ctx, a)
	if err != nil {
		return
	}
	// 学堂上新按 owner 号广播:同一代理号下所有 bound 租户同属该代理→自有域名一致,按 agentTenantID 解析一次基址
	// (platform 号 agentTenantID=0 → 回落中心域)(deep-review M-3)。
	jump := s.jumpURLForTenant(agentTenantID, path)
	data := s.renderData(rule, EventSchoolNew, map[string]string{
		"title": orDash(title), "category": orDash(category), "time": nowBeijing(),
	})
	const batch = 200
	var lastID int64
	for {
		if ctx.Err() != nil { // 看门狗到点即止(deep-review L-7)
			return
		}
		var fs []Follower
		if err := s.db.WithContext(ctx).Where("mp_account_id = ? AND subscribed = 1 AND is_operator = 1 AND id > ?", a.ID, lastID).
			Order("id ASC").Limit(batch).Find(&fs).Error; err != nil || len(fs) == 0 {
			return
		}
		for _, f := range fs {
			lastID = f.ID
			if f.BoundTenantID > 0 && s.tenantPrefDisabled(f.BoundTenantID, EventSchoolNew) {
				continue // 该企业关闭了学堂上新通知
			}
			_ = sendTemplateMessage(ctx, token, f.OpenID, rule.TemplateID, jump, data)
		}
		if len(fs) < batch {
			return
		}
	}
}

// ── 关注绑定二维码 ───────────────────────────────────────────────────────────

// BindQRCodeForTenant 生成「关注上级(代理/中心)号 + 绑定本企业」的带参二维码(scene=bind_<tenantID>)。
// 企业运营者扫码关注后被标 is_operator=1 且 bound_tenant_id=tenantID,此后接收本企业的业务通知/学堂上新。
// 仅认证服务号可生成动态码;否则回落静态图;上级未配/未启用 → (nil)。
func (s *Service) BindQRCodeForTenant(ctx context.Context, tenantID int64) (account *Account, imageURL string, dynamic bool, err error) {
	a, _ := s.ResolveForTenant(tenantID)
	if a == nil {
		return nil, "", false, nil
	}
	if a.AccountType == AccountService && a.AppSecretCipher != "" {
		scene := bindScene(tenantID)
		cacheKey := a.AppID + ":" + scene
		s.mu.Lock()
		if e, ok := s.qr[cacheKey]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return a, e.url, true, nil
		}
		s.mu.Unlock()
		if token, terr := s.getAccessToken(ctx, a); terr == nil {
			if img, _, qerr := createSceneQRCode(ctx, token, scene, 2592000); qerr == nil {
				s.mu.Lock()
				if e, ok := s.qr[cacheKey]; ok && time.Now().Before(e.expires) {
					img = e.url
				} else {
					s.qr[cacheKey] = qrEntry{url: img, expires: time.Now().Add(29 * 24 * time.Hour)}
				}
				s.mu.Unlock()
				return a, img, true, nil
			}
		}
	}
	return a, a.QRImageURL, false, nil
}

// bindScene 绑定带参码 scene(新前缀 bind_;HandleEvent 兼容旧 ops_)。
func bindScene(tenantID int64) string { return "bind_" + strconv.FormatInt(tenantID, 10) }

// ── 小工具 ───────────────────────────────────────────────────────────────────

func td(value string) templateData { return templateData{Value: value} }

// beijingLoc 北京时区(可视化产出锁 Asia/Shanghai,避免宿主/容器 TZ=UTC 把时间算早 8 小时)。
func beijingLoc() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

func nowBeijing() string { return time.Now().In(beijingLoc()).Format("2006-01-02 15:04") }

// joinJump 把基址 base 与相对/绝对 path 拼成最终跳转 URL(path 已是 http(s) 则直返)。
func joinJump(base, path string) string {
	if path == "" {
		return base
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return base + path
}

// jumpURLForTenant 按租户归属解析跳转基址:归属代理有【已验证自有域名】→ 用其域名;否则回落中心域
// (cfg.Site.URL)。与 branding 白标域名同口径,避免代理白标客户的推送深链落到中心主域(deep-review M-3)。
func (s *Service) jumpURLForTenant(tenantID int64, path string) string {
	base := s.siteURL
	if hb := s.tenantHostBase(tenantID); hb != "" {
		base = hb
	}
	return joinJump(base, path)
}

// tenantHostBase 归属代理已验证自有域名 → "https://<域名>";平台直客/未配/未验证 → ""(调用方回落中心域)。
func (s *Service) tenantHostBase(tenantID int64) string {
	agentID := s.resolveOwnerAgent(tenantID)
	if agentID <= 0 {
		return ""
	}
	var b struct {
		CustomDomain     string
		DomainVerifiedAt *time.Time
	}
	if err := s.db.Table("agent_brandings").Select("custom_domain, domain_verified_at").
		Where("agent_tenant_id = ?", agentID).Take(&b).Error; err != nil {
		return ""
	}
	if strings.TrimSpace(b.CustomDomain) != "" && b.DomainVerifiedAt != nil {
		return "https://" + strings.TrimRight(strings.TrimSpace(b.CustomDomain), "/")
	}
	return ""
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
