// txntarget.go 代理流水「目标企业」读时解析(纯展示增强)。
//
// 代理钱包/算力流水只存 (biz_type, ref_type, ref_id),用户在流水列表里看不出
// 「这笔是给哪家企业充的值 / 赚的是哪家企业的差价」。这里按 ref 语义批量反查并填充
// Transaction 的非持久字段 TargetTenantID/TargetTenantName:
//
//	agent_grant_out + ref_type=agent_topup|signup_gift → ref_id 即客户租户 id(写入时已带)
//	agent_earning / refund                             → revenue_shares 同 ref 的 payer_tenant_id
//	ref_type=node_grant(节点给客户充值)                  → 客户是节点本地实体,中心解析不出,
//	                                                     由节点侧(NodeAccountHandler)拿本地账册补齐
//
// 解析失败/查不到一律静默跳过(目标企业留空),绝不影响流水列表主流程。
// 每页 ≤ pageSize 行:payer 反查逐行点查(ref 双列索引),企业名一次批量查,代价可忽略。
package handlers

import (
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

// enrichOrgWalletInfo 给企业列表逐行填充「余额 + 最近自助充值」(R4 企业列表展示)。
// w 为 nil / 空页时跳过。批量两次查询(余额 + 最近充值),代价随页大小线性,可忽略。
func enrichOrgWalletInfo(rows []tenant.Organization, w *wallet.Service) {
	if w == nil || len(rows) == 0 {
		return
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	balances, _ := w.BalancesByTenants(ids)
	recharges, _ := w.LastRechargeByTenants(ids)
	for i := range rows {
		id := rows[i].ID
		rows[i].BalanceCents = balances[id] // 缺账户=0
		if r, ok := recharges[id]; ok {
			rows[i].LastRechargeCents = r.Cents
			at := r.At
			rows[i].LastRechargeAt = &at
		}
	}
}

// txnTargetRow 钱包/算力两种流水行的统一可写视图,使两处 enrich 共用同一套解析规则。
type txnTargetRow struct {
	tenantID int64
	biz      string
	refType  string
	refID    int64
	set      func(id int64, name string)
}

// resolveTxnTargets 对一页流水行解析「目标企业」并回填。
// tenants/pr 任一为 nil 直接跳过(未注入该能力的部署形态/路由)。
func resolveTxnTargets(rows []txnTargetRow, tenants *tenant.Service, pr *pricing.Service) {
	if tenants == nil || pr == nil || len(rows) == 0 {
		return
	}
	type hit struct {
		row    *txnTargetRow
		target int64
	}
	hits := make([]hit, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		var target int64
		switch {
		// 代理给客户充值/新客赠送:写入时 ref_id 就是客户租户 id(只认扣减方 grant_out;
		// 客户入账行 grant_in 的 ref_id 是代理 id,语义是"来源"而非"目标",不解析)。
		case (r.biz == wallet.BizGrantOut) && (r.refType == "agent_topup" || r.refType == "signup_gift"):
			target = r.refID
		// 删除客户返还代理:代理入账行 ref_id 即被删客户(客户侧扣减行 ref_id 也=客户,但 target==tenantID 会被下方过滤)。
		// 被删客户已软删,NamesByIDs 查不到名 → 目标列显示 #id;客户名另由流水 memo 快照("删除客户「XX」返还…")。
		case r.biz == wallet.BizReclaim && r.refType == "customer_reclaim":
			target = r.refID
		// 分账收益/退款冲销:ref 与 revenue_shares 同源,payer 即付费客户。
		// 节点客户消费的分账 payer 记的是代理自己(中心不知节点客户),payer==本人时跳过,
		// 由节点侧拿本地账册解析,避免中心把节点本地 id 错配成中心同号企业。
		case r.biz == wallet.BizAgentEarning || r.biz == wallet.BizRefund:
			if p := pr.PayerOfRef(r.refType, r.refID); p > 0 && p != r.tenantID {
				target = p
			}
		}
		if target > 0 && target != r.tenantID {
			hits = append(hits, hit{row: r, target: target})
		}
	}
	if len(hits) == 0 {
		return
	}
	ids := make([]int64, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, h.target)
	}
	names, err := tenants.NamesByIDs(ids)
	if err != nil {
		names = map[int64]string{} // 取名失败仍回填 id,前端显示 #id
	}
	for _, h := range hits {
		h.row.set(h.target, names[h.target])
	}
}

// enrichWalletTxnTargets 为余额流水填充目标企业。
func enrichWalletTxnTargets(rows []wallet.Transaction, tenants *tenant.Service, pr *pricing.Service) {
	views := make([]txnTargetRow, len(rows))
	for i := range rows {
		t := &rows[i]
		views[i] = txnTargetRow{
			tenantID: t.TenantID, biz: t.BizType, refType: t.RefType, refID: t.RefID,
			set: func(id int64, name string) { t.TargetTenantID, t.TargetTenantName = id, name },
		}
	}
	resolveTxnTargets(views, tenants, pr)
}

// enrichCreditTxnTargets 为算力流水填充目标企业(biz 常量与 wallet 同值,共用解析规则)。
func enrichCreditTxnTargets(rows []credit.Transaction, tenants *tenant.Service, pr *pricing.Service) {
	views := make([]txnTargetRow, len(rows))
	for i := range rows {
		t := &rows[i]
		views[i] = txnTargetRow{
			tenantID: t.TenantID, biz: t.BizType, refType: t.RefType, refID: t.RefID,
			set: func(id int64, name string) { t.TargetTenantID, t.TargetTenantName = id, name },
		}
	}
	resolveTxnTargets(views, tenants, pr)
}
