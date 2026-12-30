// node.go 联邦节点 handler:超管签发/管理授权(P6.1)+ 发布包(P6.2)+ 节点端点(P6.2/P6.3)。
package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/imagegen"
	"github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/payment"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	"github.com/yuanxujie/geo-system/internal/infra/embedder"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// ── 超管:节点授权管理 ────────────────────────────────────────────────────────

type NodeAdminHandler struct {
	Svc     *node.Service
	Release *node.ReleaseService
	Tenants *tenant.Service // 签发/吊销 license 时联动代理的「独立部署」入口开关
}

// IssueLicense POST /api/v1/admin/node/licenses  body: {agent_tenant_id, label, expires_at?}
// 响应里的 license_key 是明文,仅此一次完整返回,请代理妥善保存。
func (h *NodeAdminHandler) IssueLicense(c *gin.Context) {
	var req struct {
		AgentTenantID int64  `json:"agent_tenant_id"`
		Label         string `json:"label"`
		ExpiresAt     string `json:"expires_at"` // RFC3339,可空
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var exp *time.Time
	if v := strings.TrimSpace(req.ExpiresAt); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "expires_at 格式应为 RFC3339"})
			return
		}
		exp = &t
	}
	// license 只能签发给代理(org_type=agent):避免误给企业签发并把其 node_deploy_enabled 置 1,
	// 与 SetNodeDeploy 经 requireAgent 的防误开门禁保持一致。
	if h.Tenants != nil {
		if o, err := h.Tenants.Get(req.AgentTenantID); err != nil || o.OrgType != "agent" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "license 只能签发给代理"})
			return
		}
	}
	lic, err := h.Svc.Issue(req.AgentTenantID, req.Label, exp)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 签发即开启该代理的「独立部署」入口(与显式开关联动)。best-effort,失败不阻断签发。
	if h.Tenants != nil {
		_ = h.Tenants.SetNodeDeployEnabled(req.AgentTenantID, 1)
	}
	c.JSON(http.StatusOK, gin.H{
		"license_key": lic.LicenseKey, // 仅此一次明文返回
		"license":     lic.View(),
	})
}

// ListLicenses GET /api/v1/admin/node/licenses?page&page_size
func (h *NodeAdminHandler) ListLicenses(c *gin.Context) {
	rows, total, err := h.Svc.List(atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// RevokeLicense DELETE /api/v1/admin/node/licenses/:id
func (h *NodeAdminHandler) RevokeLicense(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	lic, _ := h.Svc.Get(id) // 先取归属代理,用于吊销后判断是否需关闭其部署入口
	if err := h.Svc.Revoke(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 若该代理已无其它有效 license,自动关闭其「独立部署」入口。best-effort,不阻断吊销。
	if lic != nil && h.Tenants != nil {
		if has, _ := h.Svc.HasActiveLicense(lic.AgentTenantID); !has {
			_ = h.Tenants.SetNodeDeployEnabled(lic.AgentTenantID, 0)
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DeleteLicense DELETE /api/v1/admin/node/licenses/:id/purge  物理删除一张【已吊销】的授权(从列表移除)。
// 与 RevokeLicense(吊销=置 revoked)分两步:必须先吊销再删除,避免误删仍在用的授权。
func (h *NodeAdminHandler) DeleteLicense(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	if err := h.Svc.DeleteRevoked(id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ListContentReports GET /api/v1/admin/node/content-reports  超管查阅各节点内容概况。
func (h *NodeAdminHandler) ListContentReports(c *gin.Context) {
	rows, total, err := h.Svc.ListReports(atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ── 超管:发布包(中心现编现打) ──────────────────────────────────────────────

// ReleaseStatus GET /api/v1/admin/node/release/status  打包环境是否就绪 + 目标平台 + 工具链总览。
func (h *NodeAdminHandler) ReleaseStatus(c *gin.Context) {
	ready, reason := h.Release.Ready()
	c.JSON(http.StatusOK, gin.H{
		"ready":               ready,
		"reason":              reason,
		"target":              h.Release.Target(),
		"default_central_api": node.CentralAPI(),
		"toolchain":           h.Release.ToolchainState(),
	})
}

// ToolchainStatus GET /api/v1/admin/node/release/toolchain  工具链总览 + 自动安装进度。
func (h *NodeAdminHandler) ToolchainStatus(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"toolchain": h.Release.ToolchainState()})
}

// InstallToolchain POST /api/v1/admin/node/release/toolchain/install  body: {mirror?, version?}
// 异步:立即返回当前进度,后续经 ToolchainStatus 轮询。
func (h *NodeAdminHandler) InstallToolchain(c *gin.Context) {
	var req struct {
		Mirror  string `json:"mirror"`  // 镜像源 key;空=默认镜像
		Version string `json:"version"` // Go 版本;空=跟随源码 go.mod
	}
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&req)
	}
	if err := h.Release.InstallGoToolchain(req.Mirror, req.Version); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "toolchain": h.Release.ToolchainState()})
}

// BuildRelease POST /api/v1/admin/node/release/build  body: {version?, notes?}
// 异步:立即返回 building 记录,完成后状态转 ready/failed。
func (h *NodeAdminHandler) BuildRelease(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Version    string `json:"version"`
		Notes      string `json:"notes"`
		Changelog  string `json:"changelog"`   // 对外「更新内容」,随 fed 下发给节点/代理展示
		CentralAPI string `json:"central_api"` // 打包进节点 config 的中心地址;留空用写死默认
	}
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&req)
	}
	rel, err := h.Release.StartBuild(req.Version, req.Notes, req.Changelog, req.CentralAPI, cl.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"release": rel})
}

// ListReleases GET /api/v1/admin/node/release?page&page_size
func (h *NodeAdminHandler) ListReleases(c *gin.Context) {
	rows, total, err := h.Release.List(atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// DownloadRelease GET /api/v1/admin/node/release/:version/download  超管下载产物。
func (h *NodeAdminHandler) DownloadRelease(c *gin.Context) {
	rel, err := h.Release.Get(c.Param("version"))
	if err != nil || rel.Status != node.ReleaseReady {
		c.JSON(http.StatusNotFound, gin.H{"error": "发布包不存在或未就绪"})
		return
	}
	c.FileAttachment(h.Release.FilePath(rel), rel.Filename)
}

// DeleteRelease DELETE /api/v1/admin/node/release/:version  删除发布包(磁盘产物 + 记录)。构建中的不可删。
func (h *NodeAdminHandler) DeleteRelease(c *gin.Context) {
	if err := h.Release.Delete(c.Param("version")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetReleaseDistributable PUT /api/v1/admin/node/release/:version/distributable  body:{distributable:bool}
// 开启/关闭发布包分发。开启后节点 Latest() 才能拉到该版本并提示更新。
func (h *NodeAdminHandler) SetReleaseDistributable(c *gin.Context) {
	var req struct {
		Distributable bool `json:"distributable"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	if err := h.Release.SetDistributable(c.Param("version"), req.Distributable); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "distributable": req.Distributable})
}

// SetReleaseChangelog PUT /api/v1/admin/node/release/:version/changelog  body:{changelog:string}
// 构建后单独编辑「更新内容」(对外更新日志)。打包时也可填,这里支持事后修订文案。
func (h *NodeAdminHandler) SetReleaseChangelog(c *gin.Context) {
	var req struct {
		Changelog string `json:"changelog"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	if err := h.Release.UpdateChangelog(c.Param("version"), req.Changelog); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 节点自更新(node 模式 super_admin:一键从中心拉取最新可分发版本并应用)───────────

// NodeUpdateHandler 仅 node 模式注册;依赖 node.UpdateService(经 fedClient 与中心通信)。
type NodeUpdateHandler struct {
	Svc *node.UpdateService
}

// CheckUpdate GET /api/v1/admin/system/update/check  查询中心是否有新版本。
func (h *NodeUpdateHandler) CheckUpdate(c *gin.Context) {
	res, err := h.Svc.CheckUpdate()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// StartUpdate POST /api/v1/admin/system/update/apply  发起一键更新(异步;Linux 全自动,Windows 半自动)。
func (h *NodeUpdateHandler) StartUpdate(c *gin.Context) {
	if err := h.Svc.StartUpdate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "status": h.Svc.Status()})
}

// UpdateStatus GET /api/v1/admin/system/update/status  轮询更新进度。
func (h *NodeUpdateHandler) UpdateStatus(c *gin.Context) {
	c.JSON(http.StatusOK, h.Svc.Status())
}

// ── 代理端:下载发布包(自助独立部署) ───────────────────────────────────────

type AgentNodeHandler struct {
	Release *node.ReleaseService
	Tenants *tenant.Service // 门禁:仅 node_deploy_enabled=1 的代理可查看/下载发布包
}

// deployAllowed 当前代理是否被超管开放「独立部署」。后端硬门禁,防止前端隐藏菜单后被直接调接口绕过。
func (h *AgentNodeHandler) deployAllowed(c *gin.Context) bool {
	if h.Tenants == nil {
		return false
	}
	o, err := h.Tenants.Get(middleware.MustClaims(c).TenantID)
	return err == nil && o.NodeDeployEnabled == 1
}

// LatestRelease GET /api/v1/agent/node/release/latest  代理查看最新可用发布包。
func (h *AgentNodeHandler) LatestRelease(c *gin.Context) {
	if !h.deployAllowed(c) {
		// 未开通独立部署:与"暂无发布包"一致地返回 available:false,前端不渲染下载区。
		c.JSON(http.StatusOK, gin.H{"available": false})
		return
	}
	rel, err := h.Release.Latest()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"available": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"available":    true,
		"version":      rel.Version,
		"size_bytes":   rel.SizeBytes,
		"sha256":       rel.SHA256,
		"target":       rel.Target,
		"changelog":    rel.Changelog,
		"download_url": "/api/v1/agent/node/release/" + rel.Version + "/download",
	})
}

// DownloadRelease GET /api/v1/agent/node/release/:version/download  代理下载发布包。
func (h *AgentNodeHandler) DownloadRelease(c *gin.Context) {
	if !h.deployAllowed(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "未开通独立部署,请联系平台开通"})
		return
	}
	rel, err := h.Release.Get(c.Param("version"))
	if err != nil || rel.Status != node.ReleaseReady {
		c.JSON(http.StatusNotFound, gin.H{"error": "发布包不存在或未就绪"})
		return
	}
	c.FileAttachment(h.Release.FilePath(rel), rel.Filename)
}

// ── 节点本地 admin:中心额度(经 FedClient 代理到中心) ────────────────────────
// 仅 node 模式装配(a.fedClient 非 nil)。节点运营者在 /admin 查看/充值其中心账户额度。

type NodeAccountHandler struct {
	Fed     *node.FedClient
	Pricing *pricing.Service // 给客户充值的 saga 驱动(NodeGrantToCustomer)+ 流水目标客户本地反查
	Wallet  *wallet.Service  // 充值后回读客户余额
	Credit  *credit.Service  // 充值后回读客户算力
	Tenants *tenant.Service  // 可 nil:流水「目标企业」名称按节点本地组织表补齐
	// NodeAgentID 可 nil:返回本节点所属代理 id(从中心 fed.Account 学得)。
	// 用于 FinanceSummary 就地聚合本地 C端企业(parent_agent_id=本节点代理 id)的充值与分成(R4)。
	NodeAgentID func() int64
}

// FinanceSummary GET /api/v1/admin/node-account/finance-summary — 节点代理「C端累计充值 + 我的累计分成收益」(R4)。
// 节点的 C端=本地企业(parent_agent_id=本节点代理 id),充值流水与分账都在节点本地库,故就地聚合不走 fed;
// 口径与中心代理 WalletHandler.AgentFinanceSummary 完全一致(充值仅 biz_type='recharge';收益=revenue_shares.agent_profit_cents)。
func (h *NodeAccountHandler) FinanceSummary(c *gin.Context) {
	var agentID int64
	if h.NodeAgentID != nil {
		agentID = h.NodeAgentID()
	}
	var customerRecharge, earnings int64
	if h.Wallet != nil && agentID > 0 {
		v, err := h.Wallet.CustomerRechargeByAgent(agentID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		customerRecharge = v
	}
	if h.Pricing != nil && agentID > 0 {
		m, err := h.Pricing.EarningsByAgents([]int64{agentID})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		earnings = m[agentID]
	}
	c.JSON(http.StatusOK, gin.H{
		"customer_recharge_cents": customerRecharge,
		"earnings_cents":          earnings,
	})
}

// Account GET /api/v1/admin/node-account  节点查询其在中心的余额/算力。
func (h *NodeAccountHandler) Account(c *gin.Context) {
	acct, err := h.Fed.Account()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法连接中心:" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"credits":          acct.Credits,
		"balance_cents":    acct.BalanceCents,
		"credits_per_yuan": acct.CreditsPerYuan,
		"pool_credits":     acct.PoolCredits,
		"pool_cents":       acct.PoolCents,
	})
}

// Transactions GET /api/v1/admin/node-account/transactions?kind=balance|credit&page=&page_size=
// 节点查询其代理在中心账户的资金流水(余额/算力两本账,数据在中心库按 NodeAgentTenantID 隔离)。
// 中心返回 {items,total} 原样透传给前端,与中心代理端 /agent/wallet/transactions 同形。
func (h *NodeAccountHandler) Transactions(c *gin.Context) {
	kind := c.Query("kind")
	if kind != "credit" {
		kind = "balance"
	}
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 20)
	raw, err := h.Fed.WalletTransactions(kind, page, pageSize)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法连接中心:" + err.Error()})
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", h.fillLocalTxnTargets(raw))
}

// fillLocalTxnTargets 节点侧补齐中心透传流水的「目标企业」。
//
// 中心在透传前已填好它认识的目标(中心实体);但节点客户是节点本地实体——给客户充值
// (ref_type=node_grant)、客户消费分账(node<lic>:article|image|metric|media)、余额兑算力
// (node<lic>:convert)这些行,中心既不知道客户 id 也没有名称,只能由节点拿本地账册
// (node_grant_record / revenue_shares / node_convert_record + organizations)反查回填。
// 名称只对【节点自己解析出的 id】补查本地组织表;中心已填 id 的行绝不拿本地表重查
// (中心 id 与节点本地 id 是两个号段空间,同号不同企业,重查必错配)。
// 纯展示增强:任何解析/反序列化失败都原样透传,绝不影响流水主流程。
func (h *NodeAccountHandler) fillLocalTxnTargets(raw json.RawMessage) json.RawMessage {
	if h.Pricing == nil || h.Tenants == nil {
		return raw
	}
	var resp struct {
		Items []map[string]any `json:"items"`
		Total json.Number      `json:"total"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // 保号:余额分/流水 id 不经 float64 往返
	if dec.Decode(&resp) != nil || len(resp.Items) == 0 {
		return raw
	}
	asInt64 := func(v any) int64 {
		n, ok := v.(json.Number)
		if !ok {
			return 0
		}
		i, _ := n.Int64()
		return i
	}
	// 第一遍:本地反查目标客户 id;第二遍:批量取名后回填(只针对本遍解析出的行)。
	resolved := map[int64][]map[string]any{}
	for _, it := range resp.Items {
		if asInt64(it["target_tenant_id"]) > 0 {
			continue // 中心已解析(中心实体),名称同源,不动
		}
		refType, _ := it["ref_type"].(string)
		cid := h.Pricing.NodeResolveTxnCustomer(refType, asInt64(it["ref_id"]))
		if cid <= 0 {
			continue
		}
		it["target_tenant_id"] = cid
		resolved[cid] = append(resolved[cid], it)
	}
	if len(resolved) == 0 {
		return raw // 没有新解析出的行,原样透传(省一次重排序列化)
	}
	ids := make([]int64, 0, len(resolved))
	for id := range resolved {
		ids = append(ids, id)
	}
	if names, err := h.Tenants.NamesByIDs(ids); err == nil {
		for id, items := range resolved {
			if name := names[id]; name != "" {
				for _, it := range items {
					it["target_tenant_name"] = name
				}
			}
		}
	}
	out, err := json.Marshal(gin.H{"items": resp.Items, "total": resp.Total})
	if err != nil {
		return raw
	}
	return out
}

// GrantCustomer POST /api/v1/admin/node-account/grant-customer  body: {customer_id, balance_cents, credits}
// 节点运营者(代理)给本地企业客户充值:经中心预扣池 1:1 扣代理中心额度(硬拒绝、不透支)+ 本地入客户账。
// 替代节点上「手工调账」凭空加钱:节点给客户加钱的唯一入口,必扣代理额度。
func (h *NodeAccountHandler) GrantCustomer(c *gin.Context) {
	var req struct {
		CustomerID   int64  `json:"customer_id"`
		BalanceCents int64  `json:"balance_cents"`
		Credits      int64  `json:"credits"`
		IdemKey      string `json:"idem_key"` // 客户端幂等键:每次充值意图唯一、跨重试复用,防丢响应重试双扣
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Pricing.NodeGrantToCustomer(req.CustomerID, req.BalanceCents, req.Credits, middleware.MustClaims(c).UserID, req.IdemKey); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	bal, _ := h.Wallet.Get(req.CustomerID)
	cr, _ := h.Credit.Get(req.CustomerID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "balance_cents": bal, "credits": cr})
}

// AmnestySeed POST /api/v1/admin/node-account/amnesty-seed  运维一次性「赦免存量额度」。
// 把节点存量本地客户余额合计写入代理预扣池而【不补扣代理】(平台认历史),使存量客户既有余额在
// 「消费核销预扣池」新模型下仍可消费。中心按 license 幂等(只认一次);应在升级后、未开始新充值前执行。
func (h *NodeAccountHandler) AmnestySeed(c *gin.Context) {
	// 前置守卫:赦免汇总【全部】本地客户余额写入预扣池,只能在升级后、未开始任何新模型充值/兑换前一次性执行。
	// 若已有 node_grant_record/node_convert_record(新模型已灌过池),再赦免会把已灌部分重复计入→池翻倍、平台白付。
	if h.Pricing.HasNodePrepaidActivity() {
		c.JSON(http.StatusConflict, gin.H{"error": "本节点已存在预扣池充值/兑换记录,赦免只能在升级后、未开始任何新模型充值前执行一次;现在执行会重复计入额度,已拒绝"})
		return
	}
	credits, cents := h.Pricing.NodeLocalBalanceTotals()
	if err := h.Fed.AmnestySeed(credits, cents); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "credits": credits, "cents": cents})
}

// SignupGiftGet GET /api/v1/admin/node-account/signup-gift  节点查本代理「新客自费赠送」设置(经中心)。
func (h *NodeAccountHandler) SignupGiftGet(c *gin.Context) {
	info, err := h.Fed.SignupGift()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法连接中心:" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, info)
}

// SignupGiftSave PUT /api/v1/admin/node-account/signup-gift  {enabled, credits}
// 节点运营者(代理)开/关「新客自费赠送」并设金额;开启后节点建客户从代理中心预扣池扣赠送、不发平台份。中心做校验。
func (h *NodeAccountHandler) SignupGiftSave(c *gin.Context) {
	var req struct {
		Enabled int8  `json:"enabled"`
		Credits int64 `json:"credits"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Fed.SaveSignupGift(req.Enabled, req.Credits); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Recharge POST /api/v1/admin/node-account/recharge  {amount_cents, method}
// 返回中心支付链接,节点运营者据此完成支付,余额到账中心账户。
func (h *NodeAccountHandler) Recharge(c *gin.Context) {
	var req struct {
		AmountCents int64  `json:"amount_cents"`
		Method      string `json:"method"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	res, err := h.Fed.Recharge(req.AmountCents, req.Method)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"order_no":  res.OrderNo,
		"pay_url":   res.PayURL,
		"form_html": res.FormHTML,
		"expire_at": res.ExpireAt,
	})
}

// RechargeOrderStatus GET /api/v1/admin/node-account/recharge-orders/:orderNo
// 节点轮询其在中心的充值订单状态(只读,由中心回调驱动翻转)。
func (h *NodeAccountHandler) RechargeOrderStatus(c *gin.Context) {
	st, err := h.Fed.RechargeOrderStatus(c.Param("orderNo"), false)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, st)
}

// RechargeOrderSync POST /api/v1/admin/node-account/recharge-orders/:orderNo/sync
// 「我已完成支付」:触发中心主动向通道查单兜底回调丢失,成功即入账。
func (h *NodeAccountHandler) RechargeOrderSync(c *gin.Context) {
	st, err := h.Fed.RechargeOrderStatus(c.Param("orderNo"), true)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, st)
}

// PaymentMethods GET /api/v1/admin/node-account/payment-methods
// 节点拉中心【已启用】的支付方式,收银台只展示中心实际开通的(不再硬编码微信/支付宝/银联全集)。
func (h *NodeAccountHandler) PaymentMethods(c *gin.Context) {
	items, err := h.Fed.PaymentMethods()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// BuyCredits POST /api/v1/admin/node-account/buy-credits  {credits}
func (h *NodeAccountHandler) BuyCredits(c *gin.Context) {
	var req struct {
		Credits int64 `json:"credits"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Fed.BuyCredits(req.Credits); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 提现(节点代理把差价分账收益从中心钱包提现;经 fed 透传到中心,中心超管审批)─────────────

// Earnings GET /api/v1/admin/node-account/earnings — 本节点代理可提现收益(差价分账 − 已占用提现,经中心)。
func (h *NodeAccountHandler) Earnings(c *gin.Context) {
	avail, err := h.Fed.Earnings()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法连接中心:" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"available_cents": avail})
}

// Withdrawals GET /api/v1/admin/node-account/withdrawals — 本节点代理提现记录(经中心,原样透传 {items,total})。
func (h *NodeAccountHandler) Withdrawals(c *gin.Context) {
	raw, err := h.Fed.Withdrawals(atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法连接中心:" + err.Error()})
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

// RequestWithdrawal POST /api/v1/admin/node-account/withdrawals {amount_cents} — 节点代理发起提现(经中心)。
// 中心做可提现收益校验(只能提差价分账收益,不能把充值进货本金套现);失败回中心业务原话(如「可提现收益不足」)。
func (h *NodeAccountHandler) RequestWithdrawal(c *gin.Context) {
	var req struct {
		AmountCents int64 `json:"amount_cents"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Fed.RequestWithdrawal(req.AmountCents); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 节点本地 admin:对客户差价配置(本地编辑 → 经 FedClient 回写中心 → 即时同步回本地) ────────
// 仅 node 模式装配(a.fedClient 非 nil)。节点运营者在 /admin 配置卖给旗下企业客户的差价。

type NodePricingHandler struct {
	Fed     *node.FedClient
	Pricing *pricing.Service // 保存后即时 ImportForNode,使本地算价立刻生效(不必等 30min 周期同步)
}

// Get GET /api/v1/admin/node-pricing  读「对客户差价」配置(经中心,中心为权威)。
func (h *NodePricingHandler) Get(c *gin.Context) {
	var view pricing.AgentCustomerPricingView
	if err := h.Fed.GetCustomerPricing(&view); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法连接中心:" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, view)
}

// Save PUT /api/v1/admin/node-pricing  body: {credit:[{action,amount}], media_tiers:[...]}
// 回写中心 + 用中心返回的最新规则即时落本地库。
func (h *NodePricingHandler) Save(c *gin.Context) {
	var req struct {
		Credit []struct {
			Action string `json:"action"`
			Amount int64  `json:"amount"`
		} `json:"credit"`
		MediaTiers []pricing.Tier `json:"media_tiers"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var resp struct {
		Rules  []pricing.PricingRule   `json:"rules"`
		Prices []pricing.CreditPricing `json:"prices"`
	}
	if err := h.Fed.SaveCustomerPricing(req, &resp); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	// 中心已保存成功。即时落本地库使算价立刻生效;落库失败仅降级(周期同步会兜底),不算保存失败。
	synced := true
	if h.Pricing != nil {
		if err := h.Pricing.ImportForNode(resp.Rules, resp.Prices); err != nil {
			synced = false
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "synced": synced})
}

// ── 节点侧:拉取最新发布包(license 鉴权) ────────────────────────────────────

type NodeFedHandler struct {
	Svc       *node.Service
	Release   *node.ReleaseService
	Credit    *credit.Service
	Wallet    *wallet.Service
	Pricing   *pricing.Service
	Payment   *payment.Service
	Tenants   *tenant.Service      // Account 下发该代理的「看板真假参半」授权位(可空:空则按未授权下发)
	Rdb       *redis.Client        // "代入代理端"节点兑换 ticket 校验(可空:不支持节点代入)
	LLM       *llm.Service         // 中心代理:为节点执行 LLM(用中心平台池 tenant_id=0)
	Providers *apiprovider.Service // 中心:把平台 LLM 模型池(id/name/model,不含 key)下发给节点供企业选用
	ImageGen  *imagegen.Service    // 中心代理:为节点执行图片生成
	Media     *meiti.Service       // 中心代理:为节点拉媒体资源/下单/查状态(用中心凭据+账户)
	Embedder  *embedder.Installer  // 中心代理:把已下好的 Embedding 模型流式下发给节点(可空)
	Prompt    *prompt.Service      // 模板中心:导出系统模板(含正文)供节点拉取到本地(节点接口再对代理屏蔽正文)
	Cipher    *crypto.Cipher       // 中心 master_key 的加解密器:兼容存量加密模板的生成解密;新模板不再加密下发
}

// ── 中心代理 AI:为节点执行 LLM/图片(节点本地不配 AI,模型由中心统一提供)──────────
// 鉴权:nodeG 的 NodeLicense 中间件已校验 X-Node-License;中心恒用平台池(tenant_id=0)。
// 计费不在此:节点生成后另调 /node/credit/consume 扣中心算力(职责分离)。

type nodeLLMReq struct {
	Messages    []infrallm.Message `json:"messages"`
	Model       string             `json:"model"`
	ProviderID  int64              `json:"provider_id"` // 企业(节点本地客户)选定的中心 LLM 模型 id;中心据此 SelectByID 履约(0=中心默认池)
	Multimodal  bool               `json:"multimodal"`  // true=看图任务,中心用多模态模型(忽略 provider_id)
	Temperature float64            `json:"temperature"`
	MaxTokens   int                `json:"max_tokens"`
	BillAction  string             `json:"bill_action"` // 计费动作(article/image/metric);空=非计费调用(客服/提示词等)
	BillRefID   int64              `json:"bill_ref_id"` // 生成会话级稳定 id(与节点侧扣费/退款同 ref 去重)
	// 密文模板(节点防复刻):非空时 system 模板正文是中心 master_key 密文,节点解不开。中心用本 license
	// 无关的中心 master_key 解密 + generation.Interpolate 插值后【前置】到 system message(明文只在中心内存)。
	EncTemplate  string            `json:"enc_template"`
	TemplateVars map[string]string `json:"template_vars"`
}

// promptTemplateAAD 模板密文的「附加认证数据(域分隔)」:用它加密的密文只能用它解密。
// 收敛解密 oracle —— applyEncTemplate 据此【只能】解开模板密文,解不开用 nil AAD 加密的 api_key/cookies 等
// 机密字段密文(即便共用同一把中心 master_key)。
// ⚠ 加密侧已停用(2026-07-09 起 SystemPrompts 恢复明文下发);本常量仅供解密侧兼容
// 【存量】节点库里的密文模板(节点重新「拉取」后即不再产生密文调用)。
const promptTemplateAAD = "prompt-template"

// encTemplateNeedsBilling 防复刻硬化:带密文模板的 LLM 调用【必须计费】(BillRefID>0)。
//
// 合法的密文模板生成恒由生成管线带 BillAction=article + 会话级 BillRefID>0;而非计费调用(客服/关键词/
// 转化目标/提示词生成等)从不携带 enc_template。故「带 enc_template 却 refID<=0」必是异常请求——典型即
// 「回放模板密文 + 诱导 LLM 复述」的免费抽取尝试(nodeBillCharge 对 refID<=0 放行=免费)。据此拦截,
// 迫使每次抽取都扣代理算力,堵掉免费白嫖口(echo 通道本身固有,只能抬高门槛不能根除)。
func encTemplateNeedsBilling(req nodeLLMReq) bool {
	return req.EncTemplate != "" && req.BillRefID <= 0
}

// applyEncTemplate 密文模板内联解密(防复刻核心):节点把 system 模板正文以中心密文形式上送,
// 中心在此解密 + 插值 + 前置到 system message,再交 LLM。节点全程不接触明文,curl/DB 拿到的都是密文。
//
// 拼接口径与 generation.buildMessages 对齐:节点把 system 留成「RAG 段(以 \n\n 开头)或空」,
// 故 tplText + 原 system content 即还原完整 system(无需额外分隔符)。
// 解密失败返回 error(调用方回 502 + 冲销 serve-time 预扣);无密文则原样返回。
// 调用前置约束:带 enc_template 的请求必须计费(见 LLMComplete/LLMStream 的 refID 校验),堵免费抽取。
func (h *NodeFedHandler) applyEncTemplate(req nodeLLMReq) ([]infrallm.Message, error) {
	if req.EncTemplate == "" {
		return req.Messages, nil
	}
	if h.Cipher == nil {
		return nil, errors.New("cipher unavailable")
	}
	// 带 AAD 解密:只解得开同样打了 promptTemplateAAD 的模板密文;喂入 api_key/cookie 等 nil-AAD 密文会认证失败。
	plain, err := h.Cipher.DecryptWithAAD(req.EncTemplate, []byte(promptTemplateAAD))
	if err != nil {
		return nil, fmt.Errorf("decrypt template: %w", err)
	}
	// 插值后清理未解析 {{...}} 残留:与节点本地明文路径(generation.buildMessages)同款出口,
	// 空槽位绝不进 LLM(模型面对空槽位只能写匿名通稿)。
	tplText := generation.StripUnresolvedVars(generation.Interpolate(string(plain), req.TemplateVars))
	if tplText == "" {
		return req.Messages, nil
	}
	msgs := req.Messages
	if len(msgs) > 0 && msgs[0].Role == "system" {
		existing, _ := msgs[0].Content.(string) // 生成路径 system content 恒为 string(node 设的 RAG 段/空)
		msgs[0].Content = tplText + existing
		return msgs, nil
	}
	return append([]infrallm.Message{{Role: "system", Content: tplText}}, msgs...), nil
}

// nodeBillCharge 根治白嫖:中心 serve-time 按 (action, refID) 幂等强制扣代理算力——没付费就不给服务。
//
// 语义:
//   - refID<=0:非计费调用(客服 / 关键词·转化目标·提示词生成等本就免费的功能)→ 放行,由
//     NodeRateLimit 兜底。这是已知残余:恶意运营者可绕过自身流程、直接打本接口传 refID=0 走免费档,
//     但那等同于"狂用免费功能",中心对自有客户的免费功能同样付 LLM 成本,故按限流约束即可。
//   - refID>0 但 action 非法 / 无 Pricing:声称计费却给不出合法动作 → 拒绝,堵"伪造一个不存在的
//     零价动作来白嫖"的口子。
//   - refID>0 且 action 合法:幂等强扣代理算力(同会话 refID 只扣一次,传输层重试/成功后本地 fed
//     consume 都去重不双扣);余额不足 → false(handler 回 402)。失败生成由节点按同 refID 退款。
//
// refType 与节点 ConsumeCredit/RefundByRef 同口径(node{license}:{action}),据此跨"serve-time 预扣 /
// 成功 fed consume / 失败退款"三处去重对齐。
func (h *NodeFedHandler) nodeBillCharge(c *gin.Context, action string, refID int64) bool {
	if refID <= 0 {
		return true
	}
	if h.Pricing == nil || !isBillableAction(action) {
		return false
	}
	refType := fmt.Sprintf("node%d:%s", middleware.NodeLicenseID(c), action)
	_, err := h.Pricing.ChargeNodeCreditConsume(middleware.NodeAgentTenantID(c), action, refType, refID)
	return err == nil
}

// isBillableAction 限定可计费动作,防节点用未知动作骗到 0 价(ChargeNodeCreditConsume 对未知动作算 0)。
func isBillableAction(a string) bool {
	return a == pricing.ActionArticle || a == pricing.ActionImage || a == pricing.ActionImageAnnotate || a == pricing.ActionMetric
}

// nodeMaxTokensCeiling 中心对节点上报 max_tokens 的防御性外层上界(防 bug/恶意节点传超大值)。
// 真正的权威输出上限是中心侧所选模型在 api_providers.max_tokens 的配置值——节点上报值经此粗钳后,
// 仍会在中心 llm.resolveMaxTokens 处被该 provider 配置再封顶,故这里只留一个高位防御值。
const nodeMaxTokensCeiling = 200000

// clampNodeMaxTokens 把节点上报的 max_tokens 钳到 [0, nodeMaxTokensCeiling];≤0 视为不限(用供应商默认)。
func clampNodeMaxTokens(v int) int {
	if v < 0 {
		return 0
	}
	if v > nodeMaxTokensCeiling {
		return nodeMaxTokensCeiling
	}
	return v
}

// nodeRefundServeCharge serve-time 扣费成功、但随后中心 AI 调用失败时,就地冲销这次预扣池核销 +
// 回收已结代理利润(对偶于 nodeBillCharge),避免"扣了费却没产出"——代理利润被锁、客户额度白丢。
// 仅 refID>0 且动作可计费时有意义(否则本就未扣费,no-op)。按 ref 幂等:与节点侧 RefundNodeServeCharge
// 重复调用安全(中心 RefundNodeConsume 已退则跳过)。
func (h *NodeFedHandler) nodeRefundServeCharge(c *gin.Context, action string, refID int64) {
	if refID <= 0 || h.Pricing == nil || !isBillableAction(action) {
		return
	}
	refType := fmt.Sprintf("node%d:%s", middleware.NodeLicenseID(c), action)
	if err := h.Pricing.RefundNodeConsume(refType, refID); err != nil {
		_ = c.Error(err) // 无 logger 字段:记入 gin 错误链;节点侧退款与中心对账兜底
	}
}

// LLMModels POST /api/v1/node/llm/models —— 中心把平台 LLM 模型池(id/name/model,不含 key)
// 下发给节点,供节点企业在门户选用。节点企业选的是中心 provider id,LLM 调用时透传中心履约。
func (h *NodeFedHandler) LLMModels(c *gin.Context) {
	if h.Providers == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "providers unavailable"})
		return
	}
	zero := int64(0)
	enabled := int8(1)
	ps, err := h.Providers.List(apiprovider.ListOpts{TenantID: &zero, Kind: apiprovider.KindLLM, Enabled: &enabled})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list models failed"})
		return
	}
	items := make([]ModelOption, 0, len(ps))
	for _, p := range ps {
		items = append(items, ModelOption{ID: p.ID, Name: p.Name, Model: p.Model})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// LLMComplete POST /api/v1/node/llm/complete —— 同步 LLM。
func (h *NodeFedHandler) LLMComplete(c *gin.Context) {
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "llm unavailable"})
		return
	}
	var req nodeLLMReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if encTemplateNeedsBilling(req) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "代理中心算力值不足,请先充值"})
		return
	}
	if !h.nodeBillCharge(c, req.BillAction, req.BillRefID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "代理中心算力值不足,请先充值"})
		return
	}
	msgs, terr := h.applyEncTemplate(req) // 密文模板:中心解密+插值+前置 system(防复刻)
	if terr != nil {
		h.nodeRefundServeCharge(c, req.BillAction, req.BillRefID)
		_ = c.Error(terr)                                           // 细节记 gin 错误链,不下发(密文/key 相关)
		c.JSON(http.StatusBadGateway, gin.H{"error": "中心 AI 调用失败"}) // 不回 err 细节(防泄露)
		return
	}
	resp, err := h.LLM.Completion(c.Request.Context(), llm.ChatReq{
		TenantID: 0, Messages: msgs, Model: req.Model, PreferredProviderID: req.ProviderID, Multimodal: req.Multimodal,
		Temperature: req.Temperature, MaxTokens: clampNodeMaxTokens(req.MaxTokens),
	})
	if err != nil {
		h.nodeRefundServeCharge(c, req.BillAction, req.BillRefID) // AI 失败 → 冲销 serve-time 预扣
		// 不回传 err.Error():上游 provider 报错可能含中心的 key/baseURL 等机密,绝不下发给节点。
		c.JSON(http.StatusBadGateway, gin.H{"error": "中心 AI 调用失败"})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// LLMStream POST /api/v1/node/llm/stream —— 流式 LLM(SSE),把中心 chunk 透传给节点。
func (h *NodeFedHandler) LLMStream(c *gin.Context) {
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "llm unavailable"})
		return
	}
	var req nodeLLMReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if encTemplateNeedsBilling(req) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "代理中心算力值不足,请先充值"})
		return
	}
	if !h.nodeBillCharge(c, req.BillAction, req.BillRefID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "代理中心算力值不足,请先充值"})
		return
	}
	msgs, terr := h.applyEncTemplate(req) // 密文模板:中心解密+插值+前置 system(防复刻)
	if terr != nil {
		h.nodeRefundServeCharge(c, req.BillAction, req.BillRefID)
		_ = c.Error(terr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "中心 AI 调用失败"}) // 流未开,仍可回 JSON
		return
	}
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := c.Writer.(http.Flusher)
	w := &nodeSSEWriter{c: c, flusher: flusher}
	if err := h.LLM.Stream(c.Request.Context(), llm.ChatReq{
		TenantID: 0, Messages: msgs, Model: req.Model, PreferredProviderID: req.ProviderID, Multimodal: req.Multimodal,
		Temperature: req.Temperature, MaxTokens: clampNodeMaxTokens(req.MaxTokens),
	}, w, func(usage llm.Usage) {
		payload, err := json.Marshal(struct {
			Usage llm.Usage `json:"usage"`
		}{Usage: usage})
		if err != nil {
			return
		}
		_ = w.WriteChunk(string(payload))
		w.Flush()
	}); err != nil {
		h.nodeRefundServeCharge(c, req.BillAction, req.BillRefID) // AI 失败 → 冲销 serve-time 预扣
		// 流已开(200 头已发),只能经 SSE 通知错误;不回 err 细节(防泄露中心 key),仅附安全分类码。
		_ = w.WriteChunk(centralStreamErrorPayload(err))
		w.Flush()
	}
}

var centralStreamHTTPStatus = regexp.MustCompile(`(?i)(?:(?:llm\s+)?http|status|stream:)\s*(4[0-9]{2}|50[234])\b`)

func centralStreamErrorPayload(err error) string {
	if err == nil {
		return `{"error":"中心 AI 调用失败"}`
	}
	msg := strings.ToLower(err.Error())
	var status string
	if m := centralStreamHTTPStatus.FindStringSubmatch(msg); len(m) == 2 {
		status = m[1]
	}
	if status == "401" || status == "402" || status == "403" {
		return `{"error":"中心 AI 调用失败","code":"service_unavailable","retryable":false}`
	}
	for _, unavailable := range []string{
		"算力", "余额", "授权", "未配置",
		"select llm provider", "llm provider service unavailable", "provider not configured",
		"insufficient_quota", "invalid_api_key",
		"decrypt", "解密", "base64 decode", "ciphertext too short", "gcm open", "message authentication failed",
	} {
		if strings.Contains(msg, unavailable) {
			return `{"error":"中心 AI 调用失败","code":"service_unavailable","retryable":false}`
		}
	}
	if (strings.HasPrefix(status, "4") && status != "408" && status != "429") || strings.Contains(msg, "tenant_id required") {
		return `{"error":"中心 AI 调用失败","code":"bad_request","retryable":false}`
	}
	return `{"error":"中心 AI 调用失败","retryable":true}`
}

// ImageGenerate POST /api/v1/node/image/generate —— 同步图片生成。
func (h *NodeFedHandler) ImageGenerate(c *gin.Context) {
	if h.ImageGen == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "imagegen unavailable"})
		return
	}
	var req struct {
		Prompt     string   `json:"prompt"`
		Size       string   `json:"size"`
		Quality    string   `json:"quality"`
		Refs       []string `json:"refs"`
		BillAction string   `json:"bill_action"` // 计费动作(image);空=非计费
		BillRefID  int64    `json:"bill_ref_id"` // 图片任务 id(生成前已知,直接作 ref)
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !h.nodeBillCharge(c, req.BillAction, req.BillRefID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "代理中心算力值不足,请先充值"})
		return
	}
	// 防御:节点应在本地用自己的白标域名把参考图(Logo)绝对化后再传来;但旧版/未升级节点可能仍发
	// 相对路径(/uploads/...),中心拿这种路径调上游 gpt-image-2/多米会直接报 "image upload failed"。
	// 中心无法得知节点的对外域名、补不回来,故只保留可被上游抓取的绝对 http(s) URL,丢弃其余 —— 把
	// "带相对 Logo 必失败" 降级成 "无 Logo 但照常出图",保证封面不再因一张抓不到的参考图整体失败。
	refs := keepFetchableRefs(req.Refs)
	res, err := h.ImageGen.Generate(c.Request.Context(), imagegen.GenerateInput{
		TenantID: 0, Prompt: req.Prompt, Size: req.Size, Quality: req.Quality, Refs: refs,
	})
	if err != nil {
		h.nodeRefundServeCharge(c, req.BillAction, req.BillRefID)   // AI 失败 → 冲销 serve-time 预扣
		c.JSON(http.StatusBadGateway, gin.H{"error": "中心 AI 调用失败"}) // 防泄露中心 key
		return
	}
	c.JSON(http.StatusOK, res) // 与 imagegen.GenerateResult 同结构,节点端按同结构解码
}

// keepFetchableRefs 只保留外部生图服务能抓取的绝对 http(s) URL,丢弃相对路径/空值等。
// 中心为节点执行生图时的纵深防御:即便节点未把 Logo 绝对化就发来,也不会把相对路径带给上游致整单失败。
func keepFetchableRefs(refs []string) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		r = strings.TrimSpace(r)
		if strings.HasPrefix(r, "http://") || strings.HasPrefix(r, "https://") {
			out = append(out, r)
		}
	}
	return out
}

// nodeSSEWriter 把 llm.Service 的 chunk 以 SSE data 行写到节点的 HTTP 响应。
type nodeSSEWriter struct {
	c       *gin.Context
	flusher http.Flusher
	mu      sync.Mutex
}

func (w *nodeSSEWriter) WriteChunk(data string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.c.Writer.WriteString("data: " + data + "\n\n")
	return err
}
func (w *nodeSSEWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.flusher != nil {
		w.flusher.Flush()
	}
}
func (w *nodeSSEWriter) Done() <-chan struct{} { return w.c.Request.Context().Done() }

// ── 中心代理 媒体广场:为节点拉资源/下单/查状态(中心用中心凭据+账户履约)────────────
// 加价仍在节点本地(pricing);中心只回基础数据/底价。

func (h *NodeFedHandler) MediaProviders(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	// 节点需要完整平台清单：企业列表由节点服务层再过滤 enabled，历史订单则仍可解析停用平台履约。
	rows, err := h.Media.Providers(c.Request.Context(), false)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	// 凭证字段均已脱敏，但节点只需身份与启停信息。
	for i := range rows {
		rows[i].BaseURL = ""
		rows[i].AppKeySet = false
		rows[i].AppSecretSet = false
		rows[i].ExcludeKeywords = ""
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// mediaNamespaceID 把节点本地 order_id 按 license 命名空间,避免中心账户下跨节点/中心撞 customer_order_id。
// 约定:中心自有订单用原始 recID(< 1e9);节点订单 = licenseID*1e9 + recID(licenseID≥1 → ≥1e9,与中心不相交)。
// 边界:节点单量 < 1e9 时安全;若供应商 customer_order_id 整数范围更小,改用中心映射表。
func mediaNamespaceID(licenseID, orderID int64) int64 {
	return licenseID*1_000_000_000 + orderID
}

// validNodeOrderID 节点订单 id 须落在 [1, 1e9):否则命名空间公式可能溢出、被负数伪造去撞中心订单空间。
func validNodeOrderID(orderID int64) bool { return orderID >= 1 && orderID < 1_000_000_000 }

// MediaResources POST /api/v1/node/media/resources  body: meiti.ListOpts → {items,total}(底价)。
func (h *NodeFedHandler) MediaResources(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var opts meiti.ListOpts
	if err := c.ShouldBindJSON(&opts); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	provider, err := h.Media.ResolveProvider(c.Request.Context(), opts.ProviderID, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	opts.ProviderID = provider.ID
	rows, total, err := h.Media.Repo().List(opts)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	h.applyWholesale(middleware.NodeAgentTenantID(c), rows)
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// applyWholesale 把资源底价换算成该代理的【批发价(base + 平台对代理进货加价,合一)】并剥离 Raw。
// 节点(代理)由此只见「批发价(自己的成本)+ 自配客户加价」,绝看不到平台 base / 进货加价的拆分。
func (h *NodeFedHandler) applyWholesale(agentID int64, rows []meiti.Resource) {
	for i := range rows {
		if h.Pricing != nil {
			baseCents := int64(rows[i].Price*100 + 0.5)
			rows[i].Price = float64(h.Pricing.ResolveNodeMediaPrice(agentID, baseCents).GrossCents) / 100
		}
		rows[i].Raw = nil // 上游原始 JSON 可能含成本线索,绝不下发节点
	}
}

// MediaResource POST /api/v1/node/media/resource  body:{id} → Resource。
func (h *NodeFedHandler) MediaResource(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var req struct {
		ProviderID int64 `json:"provider_id"`
		ID         int64 `json:"id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	provider, err := h.Media.ResolveProvider(c.Request.Context(), req.ProviderID, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	row, err := h.Media.Repo().Get(req.ID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if row.ProviderID != provider.ID {
		c.JSON(http.StatusNotFound, gin.H{"error": "resource not found"})
		return
	}
	rows := []meiti.Resource{*row}
	h.applyWholesale(middleware.NodeAgentTenantID(c), rows)
	c.JSON(http.StatusOK, rows[0])
}

// MediaResourcesMany POST /api/v1/node/media/resources-many  body:{model_id,ids} → {items}。
func (h *NodeFedHandler) MediaResourcesMany(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var req struct {
		ProviderID int64   `json:"provider_id"`
		ModelID    int     `json:"model_id"`
		IDs        []int64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	provider, err := h.Media.ResolveProvider(c.Request.Context(), req.ProviderID, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rows, err := h.Media.Repo().GetMany(provider.ID, req.ModelID, req.IDs)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	h.applyWholesale(middleware.NodeAgentTenantID(c), rows)
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// MediaDispatch POST /api/v1/node/media/dispatch  body: meiti.ReceiveInput → ReceiveResult。
// 用中心凭据/账户向供应商下单;customer_order_id 按 license 命名空间防撞。
func (h *NodeFedHandler) MediaDispatch(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var in meiti.ReceiveInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !validNodeOrderID(in.CustomerOrderID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid order id"})
		return
	}
	// 纵深防御(F2):dispatch 与 charge 是两个解耦联邦端点,中心必须在【真发供应商前】校验该订单已在中心
	// 完成扣费(且未被退款冲销),否则一旦节点本地扣费有 bug/被绕过,中心就会白发稿、平台白买单。
	// 校验键与 PublishMedia 同口径:refType=node{license}:media、refID=节点本地 rec.ID(=命名空间化【前】的
	// in.CustomerOrderID)。HasActiveCharge 在 PublishMedia 成功后为真、退款后转假,正好把住"未扣费/已退款发稿"。
	if h.Pricing != nil {
		refType := fmt.Sprintf("node%d:media", middleware.NodeLicenseID(c))
		active, herr := h.Pricing.HasActiveCharge(refType, in.CustomerOrderID)
		if herr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "扣费核验失败"})
			return
		}
		if !active {
			c.JSON(http.StatusPaymentRequired, gin.H{"error": "该订单未在中心完成扣费(或已退款),拒绝发稿"})
			return
		}
	}
	in.CustomerOrderID = mediaNamespaceID(middleware.NodeLicenseID(c), in.CustomerOrderID)
	res, err := h.Media.DispatchForNode(c.Request.Context(), in)
	if err != nil {
		// 确定性业务拒单(上游 *APIError 且 errorCode 非空,如供方余额不足/资源失效/合规拒)→ 回可区分的 422 +
		// 结构化 {error_code, business_rejected},使节点能识别为「确定未受理」并立即退款(本地+中心双账本各冲销一次),
		// 而非当作传输级不确定错误永久挂账。传输级/5xx 仍回 502(节点保扣待对账,防先投后退误退)。
		var apiErr *meiti.APIError
		if errors.As(err, &apiErr) && apiErr.Code != "" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "error_code": apiErr.Code, "business_rejected": true})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// MediaOrderStatus POST /api/v1/node/media/order-status  body:{model_id,order_id} → OrderStatusResult。
func (h *NodeFedHandler) MediaOrderStatus(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var req struct {
		ProviderID      int64  `json:"provider_id"`
		ModelID         int    `json:"model_id"`
		OrderID         int64  `json:"order_id"`
		ExternalOrderID string `json:"external_order_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !validNodeOrderID(req.OrderID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid order id"})
		return
	}
	st, err := h.Media.OrderStatusForNode(c.Request.Context(), req.ProviderID, req.ModelID,
		mediaNamespaceID(middleware.NodeLicenseID(c), req.OrderID), req.ExternalOrderID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, st)
}

// MediaCallbacksPull POST /api/v1/node/media/callbacks/pull → 中心攒下的本节点订单回调事件(未投递)。
// 命名空间订单的供应商回调只打中心,经此通道回流节点,使节点订单也能被回调实时驱动(懒轮询仍兜底)。
func (h *NodeFedHandler) MediaCallbacksPull(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	rows, err := h.Media.PullNodeCallbacks(middleware.NodeLicenseID(c), 100)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// MediaCallbacksAck POST /api/v1/node/media/callbacks/ack  body:{ids:[...]} → 标记已投递。
// 节点应用成功后回执;限定本 license,防越权改他人事件。
func (h *NodeFedHandler) MediaCallbacksAck(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Media.MarkNodeCallbacksDelivered(middleware.NodeLicenseID(c), req.IDs); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// MediaFacets POST /api/v1/node/media/facets  body:{model_id,column} → {values}(筛选下拉)。
func (h *NodeFedHandler) MediaFacets(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var req struct {
		ProviderID int64  `json:"provider_id"`
		ModelID    int    `json:"model_id"`
		Column     string `json:"column"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	provider, err := h.Media.ResolveProvider(c.Request.Context(), req.ProviderID, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	vals, err := h.Media.Repo().DistinctValues(provider.ID, req.ModelID, req.Column)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"values": vals})
}

// MediaRefund POST /api/v1/node/media/refund  body:{model_id,order_id,reason} —— 中心代节点退稿。
func (h *NodeFedHandler) MediaRefund(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var req struct {
		ProviderID int64  `json:"provider_id"`
		ModelID    int    `json:"model_id"`
		OrderID    int64  `json:"order_id"`
		Reason     string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !validNodeOrderID(req.OrderID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid order id"})
		return
	}
	if err := h.Media.RefundForNode(c.Request.Context(), req.ProviderID, req.ModelID,
		mediaNamespaceID(middleware.NodeLicenseID(c), req.OrderID), req.Reason); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// MediaRewrite POST /api/v1/node/media/rewrite  body:{model_id,order_id,message,rewrite_type} —— 中心代节点改稿。
func (h *NodeFedHandler) MediaRewrite(c *gin.Context) {
	if h.Media == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "media unavailable"})
		return
	}
	var req struct {
		ProviderID  int64  `json:"provider_id"`
		ModelID     int    `json:"model_id"`
		OrderID     int64  `json:"order_id"`
		Message     string `json:"message"`
		RewriteType int    `json:"rewrite_type"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !validNodeOrderID(req.OrderID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid order id"})
		return
	}
	if err := h.Media.RewriteForNode(c.Request.Context(), req.ProviderID, req.ModelID,
		mediaNamespaceID(middleware.NodeLicenseID(c), req.OrderID), req.Message, req.RewriteType); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PricingRules GET /api/v1/node/pricing-rules —— 中心导出该代理的定价规则(媒体差价 + 算力档),
// 供节点本地算「客户应付价(含代理对客户加价)」。代理在中心配置加价,节点据此同步。
func (h *NodeFedHandler) PricingRules(c *gin.Context) {
	if h.Pricing == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pricing unavailable"})
		return
	}
	rules, prices, err := h.Pricing.ExportForNode(middleware.NodeAgentTenantID(c))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"rules": rules, "prices": prices})
}

// SystemPrompts GET /api/v1/node/prompt-templates —— 中心导出「模板中心」平台系统模板(tenant_id=0 且
// enabled=1,含正文),供独立节点拉取到本地。系统模板对所有节点一致,与归属代理无关(故不读 NodeAgentTenantID)。
// 正文落到节点后,节点本地接口仍对代理屏蔽(content_locked=1),防复刻。
//
// 正文加密已停用(产品拍板,2026-07-09):此前会用中心 master_key 加密 content 并标 content_encrypted=1
// (节点生成时把密文回中心解密)。现恢复明文下发(content_encrypted=0)——防复刻仍由 content_locked
// 视图屏蔽承担,ImportSystemTemplates 会把导入副本固定标记为 content_locked=1。
// 节点侧对存量密文模板的解密消费分支保留,用于向后兼容。
func (h *NodeFedHandler) SystemPrompts(c *gin.Context) {
	if h.Prompt == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "prompt unavailable"})
		return
	}
	rows, err := h.Prompt.ExportSystemTemplates()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"templates": rows})
}

// ArticleRewritePrompt GET /api/v1/node/article-rewrite-prompt exports only
// the platform-managed internal rewrite prompt. NodeLicense middleware protects
// this route; the prompt remains content-locked after it is cached on a node.
func (h *NodeFedHandler) ArticleRewritePrompt(c *gin.Context) {
	if h.Prompt == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "prompt unavailable"})
		return
	}
	t, err := h.Prompt.GetArticleRewritePrompt()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "article rewrite prompt unavailable"})
		return
	}
	known, _ := strconv.Atoi(c.Query("version"))
	if known > 0 && known == t.Version {
		c.JSON(http.StatusOK, gin.H{
			"changed": false,
			"version": t.Version,
			"enabled": t.Enabled == 1,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"changed": true,
		"prompt":  t,
		"version": t.Version,
		"enabled": t.Enabled == 1,
	})
}

// ArticleConversionPrompts GET /api/v1/node/article-conversion-prompts exports
// only platform-managed conversion prompt rows whose versions differ from the
// node's query-string version map. NodeLicense middleware protects this route.
func (h *NodeFedHandler) ArticleConversionPrompts(c *gin.Context) {
	if h.Prompt == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "prompt unavailable"})
		return
	}
	rows, err := h.Prompt.GetArticleConversionPrompts()
	if err != nil || len(rows) < len(prompt.ArticleConversionPromptDefinitions()) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "article conversion prompts unavailable"})
		return
	}
	changed := make([]prompt.Template, 0, len(rows))
	active := make(map[string]bool, len(rows))
	for i := range rows {
		key, ok := prompt.ArticleConversionPromptKey(rows[i].Code)
		if !ok {
			continue
		}
		active[key] = true
		known, _ := strconv.Atoi(c.Query(key))
		if known != rows[i].Version {
			changed = append(changed, rows[i])
		}
	}
	for _, def := range prompt.ArticleConversionPromptDefinitions() {
		if !active[def.Key] {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "article conversion prompts unavailable"})
			return
		}
	}
	deletedKeys := make([]string, 0)
	for key := range c.Request.URL.Query() {
		if prompt.IsCustomArticleConversionKey(key) && !active[key] {
			deletedKeys = append(deletedKeys, key)
		}
	}
	if len(changed) == 0 && len(deletedKeys) == 0 {
		c.JSON(http.StatusOK, gin.H{"changed": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{"changed": true, "prompts": changed, "deleted_keys": deletedKeys})
}

// GetCustomerPricing GET /api/v1/node/customer-pricing —— 节点拉本节点代理「对客户差价」配置(供本地编辑展示)。
// 归属代理由 X-Node-License 解析得出(中间件注入),节点改不了别家代理的配置。
func (h *NodeFedHandler) GetCustomerPricing(c *gin.Context) {
	if h.Pricing == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pricing unavailable"})
		return
	}
	view, err := h.Pricing.AgentCustomerPricing(middleware.NodeAgentTenantID(c))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, view)
}

// SaveCustomerPricing PUT /api/v1/node/customer-pricing  body: {credit:[{action,amount}], media_tiers:[...]}
// 节点本地编辑后回写中心(中心为权威 + 分账一致)。中心保存到本代理(license 归属)的:
//   - 算力:level=agent_customer, scope_id=代理ID(amount<=0 清除该动作,回落进货价不加价)
//   - 媒体:scope=agent, target=agent_customer(空 tiers 清除)
//
// 保存成功后同步返回该代理最新的定价规则,节点据此即时 ImportForNode(无需等周期同步)。
func (h *NodeFedHandler) SaveCustomerPricing(c *gin.Context) {
	if h.Pricing == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pricing unavailable"})
		return
	}
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Credit []struct {
			Action string `json:"action"`
			Amount int64  `json:"amount"`
		} `json:"credit"`
		MediaTiers []pricing.Tier `json:"media_tiers"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 先全量校验(媒体阶梯合法 + 各动作客户价≥进货档),再统一写入:避免循环中途失败留下部分写入,
	// 导致中心已改一半、节点本地完全未同步的跨端不一致。
	if err := pricing.ValidateMediaTiers(req.MediaTiers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	for _, cr := range req.Credit {
		if cr.Amount > 0 {
			if floor := h.Pricing.AgentWholesaleCredit(cr.Action, agentID); floor > 0 && cr.Amount < floor {
				c.JSON(http.StatusBadRequest, gin.H{"error": "对客户档不能低于你的进货档"})
				return
			}
		}
	}
	for _, cr := range req.Credit {
		if err := h.Pricing.SaveAgentCustomerCredit(agentID, cr.Action, cr.Amount); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	if err := h.Pricing.SaveAgentCustomerMedia(agentID, req.MediaTiers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rules, prices, err := h.Pricing.ExportForNode(agentID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "rules": rules, "prices": prices})
}

// EmbedderModel GET /api/v1/node/embedder/model  (license 鉴权)
// 中心把已下载好的 Embedding 模型目录打成 tar.gz 流式下发给节点。
// 用于节点无外网 / 不愿配镜像时直接从中心拉取(节点侧把本端点作为 ModelAsset 的首选下载源)。
// 中心模型未就绪时返回 409(此时未写任何响应体,节点会自动回落到其它下载源)。
func (h *NodeFedHandler) EmbedderModel(c *gin.Context) {
	if h.Embedder == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "embedder unavailable"})
		return
	}
	// 先就绪预检再设 gzip 头:未就绪时回干净的 application/json 409。
	// (若先设 Content-Type=gzip/Disposition 再返回 JSON,gin 不会覆盖已设的 Content-Type → 错误体被标成 gzip 附件。)
	if !h.Embedder.Ready() {
		c.JSON(http.StatusConflict, gin.H{"error": "中心 Embedding 模型尚未就绪,请先在中心「内置 Embedding 模型」安装"})
		return
	}
	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", `attachment; filename="`+embedder.ModelName+`.tar.gz"`)
	if err := h.Embedder.WriteModelTarGz(c.Writer); err != nil {
		// 已就绪但流式打包中途失败(目录被删等极小概率):响应体可能已部分提交,无法再改状态码,
		// 仅记录;节点侧解压截断包会失败并按源优先级回落其它下载源。
		_ = c.Error(err)
		return
	}
}

// ── 节点计量(中心代供:扣代理中心算力/余额 + 分账)─────────────────────────────

// Account GET /api/v1/node/account  节点查询其代理在中心的额度。
// credits/balance_cents 为代理可【再分配给客户】的中心余量;pool_* 为已分配给客户、待消费核销的预扣池余量。
func (h *NodeFedHandler) Account(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	credits, _ := h.Credit.Get(agentID)
	balance, _ := h.Wallet.Get(agentID)
	poolCredits, poolCents := h.Pricing.PoolOf(agentID)
	// 下发本节点所属代理的「看板真假参半」授权位:节点据此决定客户看板能否 ratio>0。
	// 取不到(无 Tenants/查库失败)按未授权下发,使节点 fail-closed 纯真。
	fabAllowed := false
	selfmediaAllowed := false
	customSiteAllowed := false
	if h.Tenants != nil {
		if ag, err := h.Tenants.Get(agentID); err == nil && ag != nil {
			// 须授权且代理在用(status=1):代理被停用→下发 false,节点随之回落纯真。
			fabAllowed = ag.DashboardFabricationAllowed == 1 && ag.Status == 1
			// 「自媒体发文」代理能力位同口径:须授权且代理在用;代理被停用→下发 false,节点 fail-closed。
			selfmediaAllowed = ag.SelfmediaAgentEnabled == 1 && ag.Status == 1
			// 「自定义站点」代理能力位同口径(迁移 0169)。
			customSiteAllowed = ag.CustomSiteAgentEnabled == 1 && ag.Status == 1
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"agent_tenant_id":               agentID,
		"credits":                       credits,
		"balance_cents":                 balance,
		"credits_per_yuan":              h.Credit.CreditsPerYuan(),
		"pool_credits":                  poolCredits,
		"pool_cents":                    poolCents,
		"dashboard_fabrication_allowed": fabAllowed,
		"selfmedia_agent_enabled":       selfmediaAllowed,
		"custom_site_agent_enabled":     customSiteAllowed,
	})
}

// WalletTransactions GET /api/v1/node/wallet-transactions?kind=balance|credit&page=&page_size=
// 节点代理钱包流水:列出该节点代理(NodeAgentTenantID)在中心的余额/算力流水。
// 口径与 WalletHandler.Transactions 一致(返回 {items,total}),license 中间件保证只能查自己的账。
func (h *NodeFedHandler) WalletTransactions(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 20)
	if c.Query("kind") == "credit" {
		rows, total, err := h.Credit.List(agentID, page, pageSize)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		// 中心能解析的目标企业(如中心客户)在此填好;节点本地客户(node_grant/消费分账)
		// 中心不识,留给节点侧 NodeAccountHandler.Transactions 拿本地账册补齐。
		enrichCreditTxnTargets(rows, h.Tenants, h.Pricing)
		c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
		return
	}
	rows, total, err := h.Wallet.List(agentID, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	enrichWalletTxnTargets(rows, h.Tenants, h.Pricing)
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ── 提现(中心代供:节点代理把差价分账收益从中心钱包提现;按 NodeAgentTenantID 隔离,中心超管审批)──

// Earnings GET /api/v1/node/earnings — 本节点代理可提现收益(差价分账 − 已占用提现,非钱包总额)。
func (h *NodeFedHandler) Earnings(c *gin.Context) {
	avail, err := h.Pricing.AvailableEarnings(middleware.NodeAgentTenantID(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"available_cents": avail})
}

// ListWithdrawals GET /api/v1/node/withdrawals — 本节点代理提现记录(license 中间件保证只能查自己的)。
func (h *NodeFedHandler) ListWithdrawals(c *gin.Context) {
	rows, total, err := h.Pricing.ListWithdrawals(middleware.NodeAgentTenantID(c),
		atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// RequestWithdrawal POST /api/v1/node/withdrawals {amount_cents} — 本节点代理发起提现。
// 中心锁该代理钱包行串行 + 锁内重算可提现收益校验(只能提差价分账收益,杜绝 TOCTOU 把进货本金套现),
// 落 pending 待中心超管审批。operatorID 传 0(节点运营者非中心用户,与 BuyCredits 同口径,wallet 流水记 0=系统)。
func (h *NodeFedHandler) RequestWithdrawal(c *gin.Context) {
	var req struct {
		AmountCents int64 `json:"amount_cents"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	w, err := h.Pricing.RequestWithdrawal(middleware.NodeAgentTenantID(c), req.AmountCents, 0)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, w)
}

// ConsumeCredit POST /api/v1/node/credit/consume  body: {action: article|image, ref_id}
// 节点生成文章/图片后回中心扣算力值(批发)。算力不足返回 402。
func (h *NodeFedHandler) ConsumeCredit(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Action string `json:"action"`
		RefID  int64  `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// image_annotate 是与 article/image/metric 并列的独立可计费动作(有自己的算力档),按 action 直接计价。
	if req.Action != "article" && req.Action != "image" && req.Action != "metric" && req.Action != pricing.ActionImageAnnotate {
		c.JSON(http.StatusBadRequest, gin.H{"error": "action 必须为 article/image/metric/image_annotate"})
		return
	}
	// refType 带 action,使各动作各占独立命名空间;否则各自表 id 必然碰撞,退款会错配/漏退(同一 license
	// 下各表自增 id 都从 1 开始)。image_annotate 作为独立动作,天然落 node{license}:image_annotate 桶,
	// 与图片生成 node{license}:image 物理隔离(根治此前共用 image 动作时的撞桶漏分账)。
	refType := fmt.Sprintf("node%d:%s", middleware.NodeLicenseID(c), req.Action)
	sp, err := h.Pricing.ChargeNodeCreditConsume(agentID, req.Action, refType, req.RefID)
	if err != nil {
		// 预扣池不足是确定性失败 → 402(节点 doIdempotent 视为终态不重试);db 等故障 → 500(可重试)。
		credits, _ := h.Credit.Get(agentID)
		if errors.Is(err, pricing.ErrInsufficientCredits) {
			c.JSON(http.StatusPaymentRequired, gin.H{"error": "客户额度不足,请代理给客户充值", "credits": credits})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "扣费失败", "credits": credits})
		return
	}
	credits, _ := h.Credit.Get(agentID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "consumed_credits": sp.GrossCredits, "credits_after": credits})
}

// ConvertCredits POST /api/v1/node/credit/convert  body:{cents,ref_id} → {credits}
// 节点客户用余额兑算力:在代理预扣池内按【中心权威兑换率】把 pool_cents 折成 pool_credits(价值守恒、
// 不动代理中心额度),返回折得算力值。中心按 (node{license}:convert, refID) 幂等。
func (h *NodeFedHandler) ConvertCredits(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Cents int64 `json:"cents"`
		RefID int64 `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Cents <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cents 必须为正"})
		return
	}
	refType := fmt.Sprintf("node%d:convert", middleware.NodeLicenseID(c))
	credits, err := h.Pricing.ConvertNodePoolToCredits(agentID, req.Cents, refType, req.RefID)
	if err != nil {
		if errors.Is(err, pricing.ErrInsufficientBalance) {
			c.JSON(http.StatusPaymentRequired, gin.H{"error": "预扣池余额不足,请代理先充值"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"credits": credits})
}

// ConvertRefund POST /api/v1/node/credit/convert-refund  body:{cents,credits,ref_id}
// 撤销一次池内兑换(节点本地入账失败的 saga 回滚)。按同 ref 幂等。
func (h *NodeFedHandler) ConvertRefund(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Cents   int64 `json:"cents"`
		Credits int64 `json:"credits"`
		RefID   int64 `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	refType := fmt.Sprintf("node%d:convert", middleware.NodeLicenseID(c))
	if err := h.Pricing.RevertNodePoolConvert(agentID, req.Cents, req.Credits, refType, req.RefID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PublishMedia POST /api/v1/node/media/publish  body: {base_cents, ref_id}
// 节点媒体广场发文回中心扣余额(批发)。余额不足返回 402。
func (h *NodeFedHandler) PublishMedia(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		ProviderID  int64 `json:"provider_id"`
		ModelID     int   `json:"model_id"`
		ResourceID  int64 `json:"resource_id"`
		BaseCents   int64 `json:"base_cents"`
		RetailCents int64 `json:"retail_cents"` // 节点本地实扣客户的零售价;中心据此核销预扣池,保证池扣额==本地扣额(消除漂移)
		RefID       int64 `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 防伪报:有 resource_id 时一律以中心资源的真实底价为准,绝不信节点上报的 base_cents
	// (否则恶意节点可报超低价让中心给供应商买单)。
	base := req.BaseCents
	if req.ResourceID > 0 && h.Media != nil {
		provider, perr := h.Media.ResolveProvider(c.Request.Context(), req.ProviderID, false)
		if perr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": perr.Error()})
			return
		}
		req.ProviderID = provider.ID
		if r, e := h.Media.Repo().GetByResource(req.ProviderID, req.ModelID, req.ResourceID); e == nil && r != nil {
			base = int64(r.Price*100 + 0.5)
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": "资源不存在,无法核价"})
			return
		}
	}
	if base <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "base_cents 必须为正"})
		return
	}
	refType := fmt.Sprintf("node%d:media", middleware.NodeLicenseID(c))
	sp, err := h.Pricing.ChargeNodeMediaPublish(agentID, base, req.RetailCents, refType, req.RefID)
	if err != nil {
		// 预扣池余额不足 → 402(确定性、不重试);db 等故障 → 500(可重试)。
		balance, _ := h.Wallet.Get(agentID)
		if errors.Is(err, pricing.ErrInsufficientBalance) {
			c.JSON(http.StatusPaymentRequired, gin.H{"error": "客户余额不足,请代理给客户充值", "balance_cents": balance})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "扣费失败", "balance_cents": balance})
		return
	}
	balance, _ := h.Wallet.Get(agentID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "charged_cents": sp.GrossCents, "balance_cents": balance})
}

// BuyCredits POST /api/v1/node/buy-credits  body: {credits}
// 节点用其中心余额按平台兑换率购买算力值(扣代理中心余额、加代理中心算力)。
func (h *NodeFedHandler) BuyCredits(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Credits int64 `json:"credits"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	creditsAfter, balanceAfter, err := h.Credit.BuyCredits(agentID, req.Credits, 0)
	if err != nil {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "credits": creditsAfter, "balance_cents": balanceAfter})
}

// Recharge POST /api/v1/node/recharge  body: {amount_cents, method}
// 节点充值统一回中心收款:返回中心支付链接,节点把用户/代理跳转过去支付。
func (h *NodeFedHandler) Recharge(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		AmountCents int64  `json:"amount_cents"`
		Method      string `json:"method"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	order, err := h.Payment.CreateRecharge(agentID, 0, req.AmountCents, req.Method, c.ClientIP())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"order_no":  order.OrderNo,
		"pay_url":   order.PayURL,
		"form_html": order.FormHTML,
		"expire_at": order.ExpireAt,
	})
}

// RechargeOrderStatus POST /api/v1/node/recharge/order-status  body:{order_no, sync}
// 节点查充值订单状态(订单在中心库,按节点的代理租户隔离,杜绝跨节点查单)。
// sync=true 触发中心主动向通道查单兜底回调丢失(对应节点「我已完成支付」);否则只读 DB 状态(对应轮询)。
func (h *NodeFedHandler) RechargeOrderStatus(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		OrderNo string `json:"order_no"`
		Sync    bool   `json:"sync"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var order *payment.RechargeOrder
	var err error
	if req.Sync {
		order, err = h.Payment.SyncOrder(agentID, req.OrderNo)
	} else {
		order, err = h.Payment.GetOrder(agentID, req.OrderNo)
	}
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "订单不存在"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"order_no":     order.OrderNo,
		"status":       order.Status,
		"amount_cents": order.AmountCents,
		"paid_at":      order.PaidAt,
		"expire_at":    order.ExpireAt,
	})
}

// PaymentMethods GET /api/v1/node/payment-methods
// 中心【已启用且通道已配置】的支付方式,供节点收银台只展示中心实际开通的方式(与 portal/agent 同源)。
func (h *NodeFedHandler) PaymentMethods(c *gin.Context) {
	rows, err := h.Payment.ListEnabledMethods()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// Report POST /api/v1/node/report  body: {tenants, articles, knowledge_items, images, node_version}
// 节点周期上报内容统计(元数据),供超管查阅各节点概况。
func (h *NodeFedHandler) Report(c *gin.Context) {
	var st node.ContentStats
	if err := c.ShouldBindJSON(&st); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SaveReport(middleware.NodeLicenseID(c), middleware.NodeAgentTenantID(c), st); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 顺带记录节点公网地址(用于"代入代理端"跳转);空串不覆盖。
	h.Svc.UpdateBaseURL(middleware.NodeLicenseID(c), st.BaseURL)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// RedeemImpersonate POST /api/v1/node/impersonate/redeem  body {ticket}
//
// 节点用一次性 ticket 回中心兑换"代入"授权(X-Node-License 已在中间件校验本节点身份)。
// 校验:ticket 存在且未过期、且其绑定的代理 = 本节点 license 归属代理(防止 A 节点兑换发给 B 代理的票)。
// 通过即返回 ok;ticket 立即作废(一次性,杜绝重放)。
func (h *NodeFedHandler) RedeemImpersonate(c *gin.Context) {
	if h.Rdb == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "redeem unavailable"})
		return
	}
	var req struct {
		Ticket string `json:"ticket"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Ticket) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ticket required"})
		return
	}
	ctx := c.Request.Context()
	key := impersonateTicketPrefix + strings.TrimSpace(req.Ticket)
	// GetDel 原子取值+删除:严格一次性,杜绝并发重放(取到即作废,无 TOCTOU 窗口)。
	agentID, err := h.Rdb.GetDel(ctx, key).Int64()
	if err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "ticket 无效或已过期"})
		return
	}
	if agentID != middleware.NodeAgentTenantID(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "ticket 与本节点不匹配"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "agent_tenant_id": agentID})
}

// Refund POST /api/v1/node/refund  body: {kind: credit|media, ref_id}
// 节点侧生成失败/发文驳回时回中心冲销对应计量。
func (h *NodeFedHandler) Refund(c *gin.Context) {
	var req struct {
		Kind  string `json:"kind"`
		RefID int64  `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// kind 用 action 级类型与扣费 refType 对称(article/image/metric/media/image_annotate),消除 credit 桶合并导致的退款错配。
	// image_annotate 与 image 是各自独立的命名空间桶(标注用 media_items.id、生图用 image_gen_jobs.id),退款须各回各桶。
	switch req.Kind {
	case "article", "image", "metric", "media", pricing.ActionImageAnnotate:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "kind 必须为 article/image/metric/media/image_annotate"})
		return
	}
	refType := fmt.Sprintf("node%d:%s", middleware.NodeLicenseID(c), req.Kind)
	// 预付费模型:消费冲销退回【预扣池】+ 回收已结代理差价利润(对偶于 ChargeNodeCredit/MediaConsume),
	// 不退回代理可提现余额(防额度逃逸套现)。
	if err := h.Pricing.RefundNodeConsume(refType, req.RefID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AllocateToCustomer POST /api/v1/node/customer/alloc  body: {credits, cents, ref_id}
// 节点给客户充值回中心:1:1 扣代理中心额度 + 转入代理预扣池(硬拒绝、不透支)。额度不足返回 402。
// 按 (node{license}:grant, ref_id) 幂等。
func (h *NodeFedHandler) AllocateToCustomer(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Credits int64 `json:"credits"`
		Cents   int64 `json:"cents"`
		RefID   int64 `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.RefID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid ref_id"})
		return
	}
	refType := fmt.Sprintf("node%d:grant", middleware.NodeLicenseID(c))
	if err := h.Pricing.ReserveNodePrepaid(agentID, req.Credits, req.Cents, 0, refType, req.RefID); err != nil {
		// 额度不足是确定性失败 → 402(fed 不重试);其余(db 等)→ 500(fed 可重试)。
		if errors.Is(err, pricing.ErrInsufficientCredits) || errors.Is(err, pricing.ErrInsufficientBalance) {
			credits, _ := h.Credit.Get(agentID)
			balance, _ := h.Wallet.Get(agentID)
			c.JSON(http.StatusPaymentRequired, gin.H{
				"error": "代理中心额度不足,请先充值中心账户", "credits": credits, "balance_cents": balance,
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	credits, _ := h.Credit.Get(agentID)
	balance, _ := h.Wallet.Get(agentID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "agent_credits": credits, "agent_balance_cents": balance})
}

// GrantRefund POST /api/v1/node/customer/grant-refund  body: {credits, cents, ref_id}
// 撤销一次未消费的客户充值(节点本地入账失败的 saga 回滚):扣回预扣池 + 退回代理中心额度。
func (h *NodeFedHandler) GrantRefund(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Credits int64 `json:"credits"`
		Cents   int64 `json:"cents"`
		RefID   int64 `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	refType := fmt.Sprintf("node%d:grant", middleware.NodeLicenseID(c))
	if err := h.Pricing.ReleaseNodePrepaid(agentID, req.Credits, req.Cents, refType, req.RefID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ReclaimDeletedCustomer POST /api/v1/node/customer/reclaim  body: {credits, cents, ref_id}
// 删除节点客户时把其本地剩余余额/算力(全额=代理预扣池出资)退回代理:扣回预扣池 + 退回代理中心额度。
// 落点同 GrantRefund(ReleaseNodePrepaid),但用专属 refType(node{license}:delete_reclaim)隔离审计命名空间。
func (h *NodeFedHandler) ReclaimDeletedCustomer(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Credits int64 `json:"credits"`
		Cents   int64 `json:"cents"`
		RefID   int64 `json:"ref_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.RefID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid ref_id"})
		return
	}
	refType := fmt.Sprintf("node%d:delete_reclaim", middleware.NodeLicenseID(c))
	// 用专用方法(非 ReleaseNodePrepaid):按池可用余量夹取退还,池不足不硬失败(避免节点删除记录永久卡 pending),
	// 且代理侧流水标「删除客户返还」而非「撤销充值」。
	if err := h.Pricing.ReclaimDeletedCustomerToAgent(agentID, req.Credits, req.Cents, refType, req.RefID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AmnestySeed POST /api/v1/node/customer/amnesty  body: {credits, cents}
// 一次性赦免:把节点存量本地客户余额合计写入代理预扣池而不补扣代理。按 license 幂等。
func (h *NodeFedHandler) AmnestySeed(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	licenseID := middleware.NodeLicenseID(c)
	var req struct {
		Credits int64 `json:"credits"`
		Cents   int64 `json:"cents"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Pricing.AmnestySeedPool(licenseID, agentID, req.Credits, req.Cents); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SignupGiftGet GET /api/v1/node/signup-gift  中心:返回本节点所属代理(NodeAgentTenantID)的「新客自费赠送」设置。
// 设置存于代理的中心 org 行;节点本地无此行,故经此 fed 端点读。
func (h *NodeFedHandler) SignupGiftGet(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	ag, err := h.Tenants.Get(agentID)
	if err != nil || ag == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取代理信息"})
		return
	}
	credits, _ := h.Credit.Get(agentID)
	c.JSON(http.StatusOK, gin.H{
		"enabled":          ag.AgentSignupGiftEnabled,
		"credits":          ag.AgentSignupGiftCredits,
		"agent_credits":    credits,
		"platform_default": h.Credit.NewOrgGiftCredits(),
		"max_credits":      tenant.MaxAgentSignupGiftCredits,
	})
}

// SignupGiftSave PUT /api/v1/node/signup-gift  {enabled, credits}  中心:写代理 org 行的设置(SetAgentSignupGift 做校验)。
// 代理归属由 license 解析(NodeAgentTenantID),节点无法伪造改他人配置。
func (h *NodeFedHandler) SignupGiftSave(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req struct {
		Enabled int8  `json:"enabled"`
		Credits int64 `json:"credits"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Tenants.SetAgentSignupGift(agentID, req.Enabled, req.Credits); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ReleaseLatest GET /api/v1/node/release/latest?version=<当前版本>
// 节点上报当前版本(顺便记录回连),返回中心最新可用版本与校验和。
func (h *NodeFedHandler) ReleaseLatest(c *gin.Context) {
	// 记录节点回连 + 上报的当前版本
	h.Svc.Touch(middleware.NodeLicenseID(c), c.Query("version"), c.ClientIP())
	rel, err := h.Release.Latest()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"available": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"available":    true,
		"version":      rel.Version,
		"sha256":       rel.SHA256,
		"size_bytes":   rel.SizeBytes,
		"target":       rel.Target,
		"changelog":    rel.Changelog,
		"download_url": "/api/v1/node/release/" + rel.Version + "/download",
	})
}

// ReleaseDownload GET /api/v1/node/release/:version/download  (license 鉴权)
func (h *NodeFedHandler) ReleaseDownload(c *gin.Context) {
	rel, err := h.Release.Get(c.Param("version"))
	if err != nil || rel.Status != node.ReleaseReady {
		c.JSON(http.StatusNotFound, gin.H{"error": "发布包不存在或未就绪"})
		return
	}
	c.FileAttachment(h.Release.FilePath(rel), rel.Filename)
}
