// settings.go 系统设置 admin handlers。
package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

type SettingsHandler struct {
	Svc    *systemsettings.Service
	IsNode bool // 独立节点:隐藏并拒写中心专属设置(billing 计费经济参数,node 计费回中心)
	// NodeSelfmediaAllowed 仅 node 模式注入:中心是否授权本节点代理「自媒体发文」能力
	// (selfmedia_agent_enabled,经 fed.Account 周期下发缓存;连不上中心 / 未注入 fail-closed false)。
	// 未授权时隐藏并拒写整个「自媒体发文」配置分类——与企业自媒体开关同门禁,代理控制台不再露出该 tab。
	NodeSelfmediaAllowed func() bool
}

// nodeSelfmediaAllowed 当前管理端能否查看/编辑「自媒体发文」配置分类:
// 中心(平台超管)恒可;节点(代理本人)须中心授权能力位(未注入/未授权一律否,fail-closed)。
func (h *SettingsHandler) nodeSelfmediaAllowed() bool {
	if !h.IsNode {
		return true
	}
	return h.NodeSelfmediaAllowed != nil && h.NodeSelfmediaAllowed()
}

// nodeHiddenItem 独立节点下应隐藏/拒写的配置项(整类 / 单 key 两级粒度)。
//   - billing 整类(= credit.SettingsCategory:算力兑换率/新企业赠送额度):中心专属,节点计费回中心。
//   - embedder.model_url(内置 Embedding 模型权重下载 URL):节点的【模型】由中心 /api/v1/node/embedder/model
//     下发(SetNodeCenterSourceProvider 对 "model" 生效),该 URL 在节点上不被使用 → 隐藏。
//
// 注意:embedder 的 gh_proxy_host / onnxruntime_url 【不隐藏】——onnxruntime 共享库【没有中心源】,
// 节点运行期仍需从 GitHub(经加速器)下载它,运营者必须能在节点上配置下载镜像,否则国内节点
// 在 cdn.gh-proxy.org 不通时装不上本地 embedding。要做到「节点完全不需要 embedder 配置」,
// 需另行给 onnxruntime 也加中心源(新增 /node/embedder/runtime 联邦端点),那是更大的改动。
func (h *SettingsHandler) nodeHiddenItem(category, key string) bool {
	if !h.IsNode {
		return false
	}
	if category == "billing" {
		return true
	}
	// 自媒体发文:节点代理未获中心授权该能力位(selfmedia_agent_enabled)时,隐藏整个「自媒体发文」配置分类。
	// 既驱动 List 隐藏 tab,也让 Save 拒写(防直接调 API 绕过前端隐藏);fail-closed 与企业自媒体开关一致。
	if category == "selfmedia" && !h.nodeSelfmediaAllowed() {
		return true
	}
	if category == systemsettings.CatEmbedder && key == systemsettings.KeyEmbedderModelURL {
		return true
	}
	return false
}

// nodeOnlyItem 仅在独立节点形态展示/可写的配置项(中心 admin 隐藏并拒写)。
//   - node_recharge_off(节点代理级「名下客户自助充值入口」总闸)
//   - node_credit_exchange_off(节点代理级「名下客户余额兑换算力入口」总闸,迁移0151)
//   - node_academy_off(节点代理级「名下客户运营学堂显隐」总闸,迁移0153 的节点侧对等物)
//   - node_wechat_mp_off(节点代理级「商学院·公众号推送渠道」总闸,迁移0161 的节点侧对等物)
//
// 这些闸仅对节点(=节点代理本人)有意义;中心超管的直属客户不适用此闸。中心形态下:充值/兑换/学堂
// 由各中心代理在 agent 端经 agent_recharge_enabled / agent_credit_exchange_enabled /
// agent_academy_enabled 自治,公众号推送渠道由超管在代理管理逐代理授权 wechat_mp_agent_enabled;
// 故这些项在中心配置页隐藏,避免出现"展示却不生效"的死开关。
func (h *SettingsHandler) nodeOnlyItem(category, key string) bool {
	return category == systemsettings.CatGeneral &&
		(key == systemsettings.KeyNodeRechargeOff || key == systemsettings.KeyNodeCreditExchangeOff ||
			key == systemsettings.KeyNodeAcademyOff || key == systemsettings.KeyNodeWechatMpOff)
}

// SettingItem 返回给前端的合并后视图(spec 元信息 + DB 当前值)。
//
// Label 为字段中文展示名(空则前端回退显示 Key);CategoryLabel/CategoryOrder 供配置页按分类
// 分标签页展示与排序——前端无需再硬编码分类的中文名与顺序。
type SettingItem struct {
	Category      string `json:"category"`
	CategoryLabel string `json:"category_label"`
	CategoryOrder int    `json:"category_order"`
	Key           string `json:"key"`
	Label         string `json:"label"`
	Type          string `json:"type"`
	Default       string `json:"default"`
	Value         string `json:"value"`
	Description   string `json:"description"`
	// Secret=true 的项(如打码 token)不回显真实值:Value 恒空,HasValue 表示当前是否已配置。
	Secret   bool `json:"secret"`
	HasValue bool `json:"has_value"`
}

// List GET /api/v1/admin/settings — 按 category 分组的全量列表。
// 用已注册 specs(含 billing/metric 等按域注册项),而非仅静态 AllSpecs,使计费等设置也可在后台编辑。
func (h *SettingsHandler) List(c *gin.Context) {
	specs := h.Svc.RegisteredSpecs()
	out := make([]SettingItem, 0, len(specs))
	for _, sp := range specs {
		if h.nodeHiddenItem(sp.Category, sp.Key) {
			continue // 独立节点不展示中心专属 / 节点无效的设置
		}
		if h.nodeOnlyItem(sp.Category, sp.Key) && !h.IsNode {
			continue // 节点专属设置在中心 admin 隐藏(展示却不生效=死开关)
		}
		val := h.Svc.Get(sp.Category, sp.Key)
		item := SettingItem{
			Category:      sp.Category,
			CategoryLabel: systemsettings.CategoryLabel(sp.Category),
			CategoryOrder: systemsettings.CategoryOrder(sp.Category),
			Key:           sp.Key,
			Label:         sp.Label,
			Type:          sp.Type,
			Default:       sp.Default,
			Value:         val,
			Description:   sp.Description,
		}
		if sp.Secret {
			// 敏感值(如打码 token)绝不回传浏览器:只给"是否已配置",真实值置空。
			item.Secret = true
			item.HasValue = val != ""
			item.Value = ""
		}
		out = append(out, item)
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

// SaveReq 批量保存。
type SaveSettingsReq struct {
	Items []struct {
		Category string `json:"category" binding:"required"`
		Key      string `json:"key" binding:"required"`
		Value    string `json:"value"`
	} `json:"items" binding:"required,min=1"`
}

// Save PUT /api/v1/admin/settings — 批量更新。
//
// 前端"保存"按钮一次性提交所有变更项,事务写入。
func (h *SettingsHandler) Save(c *gin.Context) {
	var req SaveSettingsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	batch := make(map[string]string, len(req.Items))
	for _, it := range req.Items {
		if h.nodeHiddenItem(it.Category, it.Key) {
			continue // 独立节点拒写中心专属 / 节点无效设置(防直接调 API 绕过前端隐藏)
		}
		if h.nodeOnlyItem(it.Category, it.Key) && !h.IsNode {
			continue // 中心拒写节点专属设置(防直接调 API 绕过前端隐藏)
		}
		value := it.Value
		if it.Category == "metric" && it.Key == metric.KeyAccountProbeWebhookURL && strings.TrimSpace(value) != "" {
			if err := metric.ValidateAccountProbeWebhookURL(value); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}
		if it.Category == credit.SettingsCategory && it.Key == credit.KeyVideoCreditsPerSecond {
			rate, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil || rate < 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "短视频每秒算力值必须是非负整数"})
				return
			}
			value = strconv.FormatInt(rate, 10)
		}
		if sp, ok := h.Svc.SpecFor(it.Category, it.Key); ok && sp.Secret && strings.TrimSpace(value) == "" {
			continue // 敏感值(如打码 token)留空 = 保持原值不变(前端不回显,空提交视为不改)
		}
		if it.Category == systemsettings.CatPortalNav {
			var ok bool
			value, ok = systemsettings.NormalizePortalNavValue(it.Key, value)
			if !ok {
				continue
			}
		}
		batch[it.Category+"."+it.Key] = value
	}
	if enabled := strings.TrimSpace(strings.ToLower(batch["metric."+metric.KeyAccountProbeEnabled])); enabled == "true" || enabled == "1" || enabled == "yes" || enabled == "on" {
		webhook := batch["metric."+metric.KeyAccountProbeWebhookURL]
		if webhook == "" {
			webhook = h.Svc.String("metric", metric.KeyAccountProbeWebhookURL)
		}
		if err := metric.ValidateAccountProbeWebhookURL(webhook); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "启用巡检前请配置有效的企业微信机器人地址"})
			return
		}
	}
	if err := h.Svc.SetBatch(batch); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "count": len(batch)})
}
