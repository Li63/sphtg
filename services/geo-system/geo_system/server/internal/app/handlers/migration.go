package handlers

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/migration"
	"github.com/yuanxujie/geo-system/internal/domain/node"
)

// ── 中心侧:被节点经 X-Node-License 调用,导出该代理名下企业数据 ──────────────────

// MigrationCentralHandler 挂在 nodeG(NodeLicense 鉴权)下。
// 归属约束:只允许导出/标记 parent_agent_id == 当前 license 绑定代理 的企业。
type MigrationCentralHandler struct {
	Svc *migration.CentralService
}

type migrationTenantIDsReq struct {
	TenantIDs []int64 `json:"tenant_ids"`
}

// Tenants GET /api/v1/node/migration/tenants —— 列本代理名下可迁移企业。
func (h *MigrationCentralHandler) Tenants(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	list, err := h.Svc.ListMigratable(agentID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if list == nil {
		list = []migration.TenantMeta{}
	}
	c.JSON(http.StatusOK, list)
}

// Export POST /api/v1/node/migration/export —— 导出选中企业数据(tar.gz)。
//
// exporter 先在内存里把全部表/文件查完、校验完才落字节,故出错时(校验/查询失败)
// 尚未写响应:这里用 buffer 收一遍,成功才回 200 + 二进制,失败回 JSON 错误 —— 不产生半截响应。
func (h *MigrationCentralHandler) Export(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req migrationTenantIDsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var buf bytes.Buffer
	if err := h.Svc.Export(&buf, agentID, req.TenantIDs, time.Now().UTC().Format(time.RFC3339)); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.Header("Content-Disposition", "attachment; filename=\"migration.tar.gz\"")
	c.Data(http.StatusOK, "application/gzip", buf.Bytes())
}

// MarkMigrated POST /api/v1/node/migration/mark-migrated —— 节点导入对账通过后回执,中心标迁出。
func (h *MigrationCentralHandler) MarkMigrated(c *gin.Context) {
	agentID := middleware.NodeAgentTenantID(c)
	var req migrationTenantIDsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.MarkMigrated(agentID, req.TenantIDs); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 节点侧:node 超管在「数据迁入」页触发,从中心拉取并导入本地库 ──────────────────

// MigrationNodeHandler 仅 node 模式注册,挂在 node 超管 admin 组下。
type MigrationNodeHandler struct {
	Fed         *node.FedClient
	Importer    *migration.ImportService
	NodeAgentID func() int64 // 本节点所属代理 id(从中心 fed.Account 学得),迁入企业归属锚定它
}

// Tenants GET /api/v1/admin/migration/tenants —— 经中心列本代理名下可迁企业。
func (h *MigrationNodeHandler) Tenants(c *gin.Context) {
	if h.Fed == nil || !h.Fed.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "节点联邦未就绪(缺 license)"})
		return
	}
	list, err := h.Fed.ListMigratableTenants()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "拉取中心可迁企业失败: " + err.Error()})
		return
	}
	if list == nil {
		list = []node.MigratableTenant{}
	}
	c.JSON(http.StatusOK, list)
}

// Import POST /api/v1/admin/migration/import —— 拉取中心数据 → 导入本地 → 回执中心标迁出。
func (h *MigrationNodeHandler) Import(c *gin.Context) {
	if h.Fed == nil || !h.Fed.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "节点联邦未就绪(缺 license)"})
		return
	}
	var req migrationTenantIDsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if len(req.TenantIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未选择要迁入的企业"})
		return
	}

	// 1) 从中心拉取迁移包(给一个宽松上限,避免大企业被请求超时掐断)。
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Minute)
	defer cancel()
	var buf bytes.Buffer
	if err := h.Fed.ExportTenants(ctx, req.TenantIDs, &buf); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "从中心拉取数据失败: " + err.Error()})
		return
	}

	// 2) 解包(校验哈希)+ 导入本地库(单事务)。
	bundle, err := migration.ReadBundle(&buf)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "迁移包损坏: " + err.Error()})
		return
	}
	agentID := int64(0)
	if h.NodeAgentID != nil {
		agentID = h.NodeAgentID()
	}
	result, err := h.Importer.Import(bundle, agentID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "导入失败(已回滚): " + err.Error()})
		return
	}

	// 3) 导入成功 → 回执中心标迁出(失败不回滚本地,改为强提示让超管处理)。
	if err := h.Fed.MarkMigrated(req.TenantIDs); err != nil {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("本地导入成功,但回执中心标记迁出失败(中心侧该企业仍可登录,需联系超管处理): %v", err))
	}
	c.JSON(http.StatusOK, result)
}
