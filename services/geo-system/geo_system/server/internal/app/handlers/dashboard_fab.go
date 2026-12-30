// handlers/dashboard_fab.go 「AI 数据看板·真假参半」逐代理授权裁决器。
//
// 看板本身(开通 + 公开分享)不受此门禁;此门禁只决定 dashboard_fake_ratio 能否 >0(掺水/美化)。
// 授权权威源是「代理」组织行的 dashboard_fabrication_allowed(由中心超管控制)。
//
// 用于三处(纵深防御,装配时为权威):
//   - AIDashboardPublicHandler.Get:装配公开看板时按 EffectiveRatio 取比例(未授权一律 0=纯真)
//   - TenantHandler/AgentHandler 的设置接口:未授权设 ratio>0 直接 403
//   - GetDashboard 类接口:回传 fabrication_allowed 驱动前端显隐滑块
package handlers

import "github.com/yuanxujie/geo-system/internal/domain/tenant"

// DashboardFabGate 裁决某企业的「看板真假参半」是否被授权。
//
//   - 中心模式:超管直客(ParentAgentID==0)恒允许(超管自己掌控,不受逐代理开关约束);
//     否则查该客户归属代理行的 dashboard_fabrication_allowed。
//   - node 模式:node 本地无该代理组织行(代理是中心实体),改用 NodeAllowed —— 由 app 启动/周期
//     从中心联邦 /node/account 拉到的缓存位;连不上中心时 fail-closed(false,纯真)。
type DashboardFabGate struct {
	Tenants     *tenant.Service // 中心:查代理行授权位
	NodeMode    bool            // 编译期固化的 node 形态
	NodeAllowed func() bool     // node:中心下发并缓存的授权位(fail-closed 默认 false)
}

// Allowed 该企业的看板是否可启用真假参半。
func (g DashboardFabGate) Allowed(org *tenant.Organization) bool {
	if org == nil {
		return false
	}
	if g.NodeMode {
		return g.NodeAllowed != nil && g.NodeAllowed()
	}
	if org.ParentAgentID == 0 {
		return true // 超管直客:不受逐代理开关约束
	}
	if g.Tenants == nil {
		return false
	}
	ag, err := g.Tenants.Get(org.ParentAgentID)
	if err != nil || ag == nil {
		return false
	}
	// 须授权且代理在用(status=1):代理被停用时其客户看板回落纯真,而非继续掺水(保护声誉);
	// 不清授权位,代理恢复后自动生效。
	return ag.DashboardFabricationAllowed == 1 && ag.Status == 1
}

// EffectiveRatio 返回装配看板应使用的真假数据百分比:
// 未授权一律 0(纯真),已授权用企业存储值(夹到 0-100)。BuildAIDashboard 据此装配。
func (g DashboardFabGate) EffectiveRatio(org *tenant.Organization) int {
	if org == nil || !g.Allowed(org) {
		return 0
	}
	return min(max(int(org.DashboardFakeRatio), 0), 100)
}
