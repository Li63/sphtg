// validate.go 自动任务模板「引用资源严格校验」。
//
// 旧病:Save/审核不校验引用,可保存外租户/已删/已停用的提示词、不存在的矩阵、失效知识条目与
// 敏感话术模板 —— 部分在执行期报错,部分被静默裁剪表现为「配置了却不生效 / 永久漏发」。
// 现在保存与审核通过前统一走 ValidateReferences:JSON 形态、存在性、租户归属、启用状态全查,
// 错误信息点名到具体 id,让用户在保存时就知道坏在哪,而不是任务夜里静默空转。
package automation

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 多选候选的挑选策略枚举(关键词矩阵/提示词共用;空串在 normalize 阶段回落 random)。
var validPickStrategies = map[string]bool{
	"":            true,
	"random":      true,
	"round_robin": true,
	"first":       true,
}

// ValidateReferences 校验模板引用的全部资源。任何一项失败返回可读错误(保存/审核直接拒绝)。
func (s *Service) ValidateReferences(t *Template) error {
	if t == nil || t.TenantID <= 0 {
		return fmt.Errorf("模板或租户缺失")
	}
	if !validPickStrategies[strings.TrimSpace(t.KeywordGroupStrategy)] {
		return fmt.Errorf("关键词矩阵策略不合法:%s(可选 random/round_robin/first)", t.KeywordGroupStrategy)
	}
	if !validPickStrategies[strings.TrimSpace(t.PromptStrategy)] {
		return fmt.Errorf("提示词模板策略不合法:%s(可选 random/round_robin/first)", t.PromptStrategy)
	}

	// 关键词矩阵:本企业、未删。normalizeKeywordGroups 已保证 KeywordGroupIDs 与 KeywordGroupID 对齐。
	kgIDs, err := parseIDList(t.KeywordGroupIDs, "keyword_group_ids")
	if err != nil {
		return err
	}
	if len(kgIDs) == 0 && t.KeywordGroupID > 0 {
		kgIDs = []int64{t.KeywordGroupID}
	}
	if err := s.assertIDsExist(kgIDs, "关键词矩阵",
		"SELECT id FROM keyword_groups WHERE id IN ? AND tenant_id = ? AND deleted_at IS NULL", t.TenantID); err != nil {
		return err
	}

	// 提示词模板:本企业模板,或平台共享(tenant_id=0 且 owner_agent_id=0);必须启用未删。
	// 代理自建模板(owner_agent_id>0)必须先经模板中心拉取成本企业副本,与 generation.resolveTemplate 同口径。
	promptIDs, err := parseIDList(t.PromptTemplateIDs, "prompt_template_ids")
	if err != nil {
		return err
	}
	promptQuery := "SELECT id FROM prompt_templates WHERE id IN ? AND enabled = 1 AND deleted_at IS NULL AND (tenant_id = ? OR (tenant_id = 0 AND owner_agent_id = 0))"
	if s.centerSharedPrompts && (s.platformPromptAllowed == nil || !s.platformPromptAllowed(t.TenantID)) {
		promptQuery = "SELECT id FROM prompt_templates WHERE id IN ? AND enabled = 1 AND deleted_at IS NULL AND tenant_id = ?"
	}
	if err := s.assertIDsExist(promptIDs, "提示词模板", promptQuery, t.TenantID); err != nil {
		return err
	}

	// 知识库条目:本企业、未删(空=自动检索全部,合法)。
	kbIDs, err := parseIDList(t.KnowledgeItemIDs, "knowledge_item_ids")
	if err != nil {
		return err
	}
	if err := s.assertIDsExist(kbIDs, "知识库条目",
		"SELECT id FROM knowledge_items WHERE id IN ? AND tenant_id = ? AND deleted_at IS NULL", t.TenantID); err != nil {
		return err
	}

	// 敏感话术模板:本企业、启用、未删。
	sensIDs, err := parseIDList(t.SensitiveTemplateIDs, "sensitive_template_ids")
	if err != nil {
		return err
	}
	if err := s.assertIDsExist(sensIDs, "敏感话术模板",
		"SELECT id FROM sensitive_phrase_templates WHERE id IN ? AND tenant_id = ? AND enabled = 1 AND deleted_at IS NULL", t.TenantID); err != nil {
		return err
	}

	// 转化目标:本企业、未删。
	goalIDs, err := parseIDList(t.ConversionGoalIDs, "conversion_goal_ids")
	if err != nil {
		return err
	}
	if err := s.assertIDsExist(goalIDs, "转化目标",
		"SELECT id FROM conversion_goals WHERE id IN ? AND tenant_id = ? AND deleted_at IS NULL", t.TenantID); err != nil {
		return err
	}
	return nil
}

// parseIDList 解析 JSON 数组形态的 id 列表:必须是 int64 数组;去 0 去重保序。
// 空/NULL 合法(返回 nil)。类型不对(如字符串数组)直接报错,不静默裁剪。
func parseIDList(raw json.RawMessage, field string) ([]int64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var ids []int64
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, fmt.Errorf("%s 格式不合法:应为整数 id 数组", field)
	}
	out := ids[:0]
	seen := map[int64]struct{}{}
	for _, v := range ids {
		if v <= 0 {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out, nil
}

// assertIDsExist 用 query(id IN ? + 归属/状态过滤)查回存活 id,点名缺失项。
func (s *Service) assertIDsExist(ids []int64, label, query string, tenantID int64) error {
	if len(ids) == 0 {
		return nil
	}
	var alive []int64
	if err := s.db.Raw(query, ids, tenantID).Scan(&alive).Error; err != nil {
		return fmt.Errorf("校验%s失败:%v", label, err)
	}
	aliveSet := make(map[int64]struct{}, len(alive))
	for _, id := range alive {
		aliveSet[id] = struct{}{}
	}
	var missing []string
	for _, id := range ids {
		if _, ok := aliveSet[id]; !ok {
			missing = append(missing, fmt.Sprintf("#%d", id))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s %s 不存在、已删除、已停用或不属于本企业,请重新选择", label, strings.Join(missing, "、"))
	}
	return nil
}
