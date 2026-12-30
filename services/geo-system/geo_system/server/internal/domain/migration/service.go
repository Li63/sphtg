package migration

import (
	"fmt"
	"io"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// CentralService 中心侧迁移编排:解析代理名下可迁企业、越权校验、流式导出、标记迁出。
//
// 越权防线:所有操作都以「调用方 license 绑定的 agentTenantID」为约束,
// 只允许导出/标记 parent_agent_id==agentTenantID 且 org_type='enterprise' 的企业。
type CentralService struct {
	tenants *tenant.Service
	export  *ExportService
	log     *zap.Logger
}

func NewCentralService(tenants *tenant.Service, export *ExportService, log *zap.Logger) *CentralService {
	if log == nil {
		log = zap.NewNop()
	}
	return &CentralService{tenants: tenants, export: export, log: log}
}

// ListMigratable 列某代理名下「可迁移」企业(org_type=enterprise、归属该代理、尚未迁出)。
func (s *CentralService) ListMigratable(agentTenantID int64) ([]TenantMeta, error) {
	if agentTenantID <= 0 {
		return nil, fmt.Errorf("无效代理")
	}
	rows, _, err := s.tenants.List(tenant.ListOpts{
		OrgType:       "enterprise",
		ParentAgentID: &agentTenantID,
		Page:          1,
		PageSize:      200,
	})
	if err != nil {
		return nil, err
	}
	out := make([]TenantMeta, 0, len(rows))
	for i := range rows {
		if rows[i].Migrated() {
			continue // 已迁出的不再列出
		}
		out = append(out, TenantMeta{ID: rows[i].ID, Name: orgName(&rows[i])})
	}
	return out, nil
}

// resolveSelected 校验选中的企业 id 都归属该代理且可迁,返回 TenantMeta 列表(保持输入去重)。
func (s *CentralService) resolveSelected(agentTenantID int64, ids []int64) ([]TenantMeta, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("未选择企业")
	}
	seen := map[int64]bool{}
	out := make([]TenantMeta, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		o, err := s.tenants.Get(id)
		if err != nil {
			return nil, fmt.Errorf("企业 %d 不存在", id)
		}
		if o.OrgType != "enterprise" {
			return nil, fmt.Errorf("企业 %d 非企业类型,不可迁移", id)
		}
		if o.ParentAgentID != agentTenantID {
			return nil, fmt.Errorf("企业 %d 不归属本代理,无权迁移", id)
		}
		out = append(out, TenantMeta{ID: o.ID, Name: orgName(o)})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("无有效可迁企业")
	}
	return out, nil
}

// Export 校验归属后流式导出选中企业数据到 w。
func (s *CentralService) Export(w io.Writer, agentTenantID int64, ids []int64, exportedAt string) error {
	tenants, err := s.resolveSelected(agentTenantID, ids)
	if err != nil {
		return err
	}
	return s.export.Export(w, agentTenantID, tenants, exportedAt)
}

// MarkMigrated node 导入对账通过后回调:校验归属后把企业标为已迁出(中心只读 + 禁登录)。
func (s *CentralService) MarkMigrated(agentTenantID int64, ids []int64) error {
	tenants, err := s.resolveSelected(agentTenantID, ids)
	if err != nil {
		return err
	}
	okIDs := make([]int64, 0, len(tenants))
	for _, t := range tenants {
		okIDs = append(okIDs, t.ID)
	}
	return s.tenants.MarkMigrated(okIDs)
}

func orgName(o *tenant.Organization) string {
	if o.DisplayName != "" {
		return o.DisplayName
	}
	return o.Name
}
