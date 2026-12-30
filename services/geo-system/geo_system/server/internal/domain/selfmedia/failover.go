package selfmedia

import (
	"encoding/json"
	"fmt"
	"sort"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// 历史账号失败转投实现。
//
// 当前线上安全合约禁止失败后自动创建兄弟账号记录。login_required
// 和 account_banned 只用于更新原账号健康状态；同一文章是否改用其它账号
// 必须由用户之后明确发起，不能由 worker 自动推导。下方查询实现暂保留仅用于
// 读取旧配置；shouldFailover 是不可绕过的总门禁。

// shouldFailover 是历史转投路径的集中门禁。所有失败码都返回 false，
// 包括看似明确发生在提交前的登录失效和账号封禁：它们也不授权系统以
// 另一个账号为同一文章新建记录。
func shouldFailover(_ string) bool {
	return false
}

// accountFailoverEnabled 读企业当前的「账号失败转投」开关(轻量列查询,与 dedupModeForTenant 同口径,
// 不经 tenant.Service 以避免热路径多拉整行;查不到/出错按关闭保守处理,绝不在故障下擅自多发)。
func (s *Service) accountFailoverEnabled(tenantID int64) bool {
	var v int8
	err := s.db.Table("organizations").
		Where("id = ?", tenantID).
		Select("selfmedia_account_failover").Scan(&v).Error
	if err != nil {
		s.log.Warn("selfmedia read selfmedia_account_failover failed, fallback off",
			zap.Int64("tenant", tenantID), zap.Error(err))
		return false
	}
	return v == 1
}

// pickFailoverSiblings 列出可转投的同平台兄弟账号(按优先级排序):同租户 + 同平台 + 未封禁 +
// 尚未为本文发过(无发布记录)。返回去重后的账号 id 列表(可空)。
// 排序与 List 顺序无关、确定性:healthy 优先,同健康度取更小 id(老账号先轮)。
// 返回列表而非单个:调用方逐个试投,某账号被 Dispatch 策略(每日上限等)跳过时还能换下一个,
// 不至于因"最佳候选恰好被某策略挡住"就整链放弃(否则其余可用账号永远轮不到)。
func (s *Service) pickFailoverSiblings(tenantID, articleID int64, platformCode string, failedAccountID int64) []int64 {
	// 已为本文建过发布记录的账号(含本次失败账号本身)= 已试过,排除以保证终止。
	// 只在自媒体记录范围内取(platform_code IN AllCodes()),与 dedup 同口径,避免共用表里媒体广场记录干扰。
	var triedIDs []int64
	if err := s.db.Model(&publish.Record{}).
		Where("tenant_id = ? AND article_id = ? AND platform_code IN ?", tenantID, articleID, AllCodes()).
		Distinct().Pluck("account_id", &triedIDs).Error; err != nil {
		s.log.Warn("selfmedia failover query tried accounts failed",
			zap.Int64("tenant", tenantID), zap.Int64("article", articleID), zap.Error(err))
		return nil
	}
	tried := map[int64]struct{}{failedAccountID: {}}
	for _, id := range triedIDs {
		tried[id] = struct{}{}
	}

	rows, _, err := s.accounts.List(platformaccount.ListOpts{
		TenantID:      tenantID,
		PlatformCodes: []string{platformCode},
		Page:          1,
		PageSize:      200,
	})
	if err != nil {
		s.log.Warn("selfmedia failover list accounts failed",
			zap.Int64("tenant", tenantID), zap.String("platform", platformCode), zap.Error(err))
		return nil
	}

	cands := make([]*platformaccount.Account, 0, len(rows))
	for i := range rows {
		a := &rows[i]
		if _, ok := tried[a.ID]; ok {
			continue
		}
		if a.Status == platformaccount.StatusBanned || a.Status == platformaccount.StatusExpired {
			continue // 封禁/登录失效账号必失败,跳过
		}
		cands = append(cands, a)
	}
	sort.SliceStable(cands, func(i, j int) bool { return failoverBetter(cands[i], cands[j]) })
	out := make([]int64, len(cands))
	for i, a := range cands {
		out[i] = a.ID
	}
	return out
}

// failoverBetter a 是否比 b 更适合转投:healthy 优先;同健康度取 id 更小(确定性,老账号先轮)。
func failoverBetter(a, b *platformaccount.Account) bool {
	ah := a.Status == platformaccount.StatusHealthy
	bh := b.Status == platformaccount.StatusHealthy
	if ah != bh {
		return ah
	}
	return a.ID < b.ID
}

// tryAccountFailover 账号失败转投入口:开关开启且失败码可转投时,按优先级逐个尝试未试过的同平台
// 兄弟账号,复用 Dispatch 为第一个被接受的账号建一条新 pending(继承去重/幂等/每日上限/内容校验全部守卫),
// 并在原失败记录上留一条步骤说明便于用户理解。返回新建记录 id(0=未转投)。
//
// 调用约束(由 processOne 保证):仅在「本 worker 确实把记录 running→failed」且失败码属"平台侧确定
// 未发出"(shouldFailover)时调用。这样:用户中途删除/中断、看门狗硬超时抢先翻 failed、6min ctx 超时
// (落 unknown,不在 shouldFailover 集合)等"平台侧是否已发出不确定"的路径都不会触发转投,杜绝双发。
//
// 逐个试投而非只试最佳:某候选被 Dispatch 策略(如每日上限)跳过(Created 为空)时继续试下一个;
// 若文章已在别处发布/排队(去重命中),所有同平台候选会被 Dispatch 一致拦下 → 自然走完循环返回 0,
// 绝不重复发布。每次只为一个账号建记录(它若再失败,会在其失败时触发下一轮转投挑下一个未试账号)。
func (s *Service) tryAccountFailover(failedRecordID, tenantID, articleID int64, platformCode string, failedAccountID, createdBy int64, code string, declareAI bool) int64 {
	if !shouldFailover(code) || !s.accountFailoverEnabled(tenantID) {
		return 0
	}
	siblings := s.pickFailoverSiblings(tenantID, articleID, platformCode, failedAccountID)
	if len(siblings) == 0 {
		s.log.Info("selfmedia account failover: no eligible sibling account left",
			zap.Int64("tenant", tenantID), zap.Int64("article", articleID), zap.String("platform", platformCode))
		return 0
	}
	for _, sib := range siblings {
		res, err := s.Dispatch(DispatchInput{
			TenantID:           tenantID,
			UserID:             createdBy,
			ArticleID:          articleID,
			AccountIDs:         []int64{sib},
			DeclareAIGenerated: declareAI, // 转投继承原失败记录上客户勾选的「AI 生成声明」
		})
		if err != nil {
			s.log.Warn("selfmedia account failover dispatch failed",
				zap.Int64("tenant", tenantID), zap.Int64("article", articleID),
				zap.String("platform", platformCode), zap.Int64("sibling", sib), zap.Error(err))
			continue
		}
		if len(res.Created) == 0 {
			// 该账号被 Dispatch 策略跳过(每日上限/内容校验/去重等):试下一个候选。
			// 去重命中时同平台候选会被一致拦下,循环走完自然返回 0,不会重复发布。
			continue
		}
		newID := res.Created[0].ID
		s.log.Info("selfmedia account failover dispatched to sibling account",
			zap.Int64("tenant", tenantID), zap.Int64("article", articleID), zap.String("platform", platformCode),
			zap.Int64("from_account", failedAccountID), zap.Int64("to_account", sib), zap.Int64("new_record", newID))
		s.appendStepNote(failedRecordID, fmt.Sprintf("发布失败,已自动转投同平台其它账号重试(新任务 #%d)", newID))
		return newID
	}
	s.log.Info("selfmedia account failover: all sibling candidates skipped by dispatch policy",
		zap.Int64("tenant", tenantID), zap.Int64("article", articleID), zap.String("platform", platformCode))
	return 0
}

// appendStepNote 在一条记录的 extra.step_history 末尾追加一条说明(读-改-写;裁到 maxStepHistory)。
// 用于在失败记录上标注「已自动转投」,让用户看懂失败任务与新任务的关联;失败仅记日志不阻断。
func (s *Service) appendStepNote(recordID int64, note string) {
	var rec publish.Record
	if err := s.db.Select("id, extra").First(&rec, recordID).Error; err != nil {
		s.log.Warn("selfmedia appendStepNote read record failed", zap.Int64("record", recordID), zap.Error(err))
		return
	}
	var ex recordExtra
	_ = json.Unmarshal(rec.Extra, &ex)
	ex.StepHistory = append(ex.StepHistory, note)
	if len(ex.StepHistory) > maxStepHistory {
		ex.StepHistory = ex.StepHistory[len(ex.StepHistory)-maxStepHistory:]
	}
	b, err := json.Marshal(ex)
	if err != nil {
		return
	}
	s.db.Model(&publish.Record{}).Where("id = ?", recordID).Update("extra", b)
}
