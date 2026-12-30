package meiti

import (
	"context"

	"gorm.io/gorm"
)

// central.go 媒体广场「节点 ↔ 中心」代理:
//   - 独立节点(node)不对接供应商、不存本地资源目录。资源/底价【实时从中心拉取】,
//     下单与状态查询【经中心用中心凭据+账户履约】;节点只在本地对其客户【加价】(pricing)。
//   - 中心侧用 DispatchForNode / OrderStatusForNode 以中心凭据为节点履约。
//
// 反向依赖规避:CentralMediaProxy 接口在本包定义,由 app 层用 FedClient 实现并注入,
// meiti 不 import node(否则 meiti→pricing→node 与 node→meiti 成环)。

// CentralMediaProxy 节点模式把媒体资源/下单/状态/退稿/改稿代理到中心。
type CentralMediaProxy interface {
	ListProviders(ctx context.Context) ([]PublicView, error)
	ListResources(ctx context.Context, opts ListOpts) ([]Resource, int64, error)
	GetResource(ctx context.Context, providerID, id int64) (*Resource, error)
	GetManyResources(ctx context.Context, providerID int64, modelID int, ids []int64) ([]Resource, error)
	DistinctValues(ctx context.Context, providerID int64, modelID int, column string) ([]string, error)
	Receive(ctx context.Context, in ReceiveInput) (*ReceiveResult, error)
	GetOrderStatus(ctx context.Context, providerID int64, modelID int, orderID int64, externalOrderID string) (*OrderStatusResult, error)
	ApplyRefund(ctx context.Context, providerID int64, modelID int, orderID int64, reason string) error
	Rewrite(ctx context.Context, providerID int64, modelID int, orderID int64, message string, rewriteType int) error
}

// SetCentral 注入中心代理(仅独立节点启动时调用)。
func (s *Service) SetCentral(c CentralMediaProxy) { s.central = c }

// IsNode 是否独立节点模式(资源/履约走中心)。
func (s *Service) IsNode() bool { return s.central != nil }

// ── 节点侧资源读取(node 走中心拉底价资源;否则本地 repo)。加价由调用方另用 pricing 叠加。──

// ResourcesList 资源列表(供 portal/agent/admin 浏览;node 实时拉中心)。
func (s *Service) ResourcesList(ctx context.Context, opts ListOpts) ([]Resource, int64, error) {
	if s.central != nil {
		return s.central.ListResources(ctx, opts)
	}
	return s.repo.List(opts)
}

// ResourceGet 单条资源(详情;node 实时拉中心)。
func (s *Service) ResourceGet(ctx context.Context, providerID, id int64) (*Resource, error) {
	if s.central != nil {
		return s.central.GetResource(ctx, providerID, id)
	}
	row, err := s.repo.Get(id)
	if err != nil {
		return nil, err
	}
	if providerID > 0 && row.ProviderID != providerID {
		return nil, gorm.ErrRecordNotFound
	}
	return row, nil
}

// ResourcesMany 批量取资源(下单 Place 用;node 实时拉中心)。
func (s *Service) ResourcesMany(ctx context.Context, providerID int64, modelID int, ids []int64) ([]Resource, error) {
	if s.central != nil {
		return s.central.GetManyResources(ctx, providerID, modelID, ids)
	}
	return s.repo.GetMany(providerID, modelID, ids)
}

// FacetValues 某媒体类型下某列的去重可选值(筛选下拉;node 实时拉中心)。
func (s *Service) FacetValues(ctx context.Context, providerID int64, modelID int, column string) ([]string, error) {
	if s.central != nil {
		return s.central.DistinctValues(ctx, providerID, modelID, column)
	}
	return s.repo.DistinctValues(providerID, modelID, column)
}

// ── 中心侧执行(供 NodeFedHandler 用中心凭据/账户为节点履约)──────────────────────

// DispatchForNode 中心代节点向供应商下单(用中心凭据)。
// in.CustomerOrderID 须已由调用方按节点(license)做命名空间,避免中心账户下跨节点撞 ID。
func (s *Service) DispatchForNode(ctx context.Context, in ReceiveInput) (*ReceiveResult, error) {
	cli, err := s.clientForProvider(in.ProviderID)
	if err != nil {
		return nil, err
	}
	return cli.Receive(ctx, in)
}

// OrderStatusForNode 中心代节点查供应商订单状态(用中心凭据)。orderID 须已做节点命名空间。
func (s *Service) OrderStatusForNode(ctx context.Context, providerID int64, modelID int, orderID int64, externalOrderID string) (*OrderStatusResult, error) {
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return nil, err
	}
	return cli.GetOrderStatusWithExternal(ctx, modelID, orderID, externalOrderID)
}

// RefundForNode 中心代节点向供应商退稿(用中心凭据)。orderID 须已做节点命名空间。
func (s *Service) RefundForNode(ctx context.Context, providerID int64, modelID int, orderID int64, reason string) error {
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return err
	}
	return cli.ApplyRefund(ctx, modelID, orderID, reason)
}

// RewriteForNode 中心代节点向供应商改稿(用中心凭据)。orderID 须已做节点命名空间。
func (s *Service) RewriteForNode(ctx context.Context, providerID int64, modelID int, orderID int64, message string, rewriteType int) error {
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return err
	}
	return cli.Rewrite(ctx, modelID, orderID, message, rewriteType)
}
