// notify.go 入站回调:上游主动通知(资源变更/安排进度/回执/退单终审/改稿留言/改稿结果)。
//
// 每个回调都是 POST {response, sign, app_key},内容用 app_key AES 加密 + PHP 序列化;
// 解密验签后按回调类型写回本地。各回调路径不同,因此由 handler 分别路由到对应方法。
//
// 失败收口:handler 的 notifyWrap 对外只回固定不透明文案(回调是公开无鉴权端点,不泄露内部
// 细节以免被当探测 oracle)。但这会让"对方报回调报错"时我方无任何线索,故此处每个回调方法用
// defer logCallbackErr 把返回的 error 统一落服务端日志——对外仍不透明,排查只看日志。
package meiti

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// nodeOrderNamespaceBase 节点(独立部署代理)订单 customer_order_id 的命名空间基数:
// 与 app/handlers.mediaNamespaceID 对齐——节点订单 = licenseID*1e9 + 本地 id(licenseID≥1 ⇒ ≥1e9),
// 中心自有订单用原始 id(<1e9)。中心收到 ≥ 该基数的回调即"节点订单",中心本地必无归档记录。
const nodeOrderNamespaceBase int64 = 1_000_000_000

// KuaiyiboCallbackItem 是快易播 3.0 统一订单回调中的单条状态。
type KuaiyiboCallbackItem struct {
	OrderID         string `json:"order_id"`
	Status          int    `json:"status"`
	ResponseMessage string `json:"response_message"`
}

// NotifyKuaiyiboOrders 处理快易播 3.0 明文 JSON 回调。该版文档没有签名字段，因而只
// 接受带 provider_id 的平台范围路径，并用订单快照中的 provider_id + 外部订单号双重定位。
func (s *Service) NotifyKuaiyiboOrders(ctx context.Context, providerID int64, items []KuaiyiboCallbackItem) error {
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return err
	}
	if !cli.isKuaiyiboV2() {
		return errors.New("该平台不是快易播 3.0 协议")
	}
	for _, item := range items {
		orderID := strings.TrimSpace(item.OrderID)
		if orderID == "" {
			continue
		}
		var rec publish.Record
		err := s.db.WithContext(ctx).
			Where("platform_code = ? AND JSON_EXTRACT(extra, '$.provider_id') = ?", PlatformCode, providerID).
			Where("JSON_UNQUOTE(JSON_EXTRACT(extra, '$.resource_order_id')) = ? OR JSON_UNQUOTE(JSON_EXTRACT(extra, '$.resource_order_num')) = ?", orderID, orderID).
			First(&rec).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			s.log.Warn("media-square kuaiyibo callback: order not found", zap.Int64("provider_id", providerID), zap.String("external_order_id", orderID))
			continue
		}
		if err != nil {
			return err
		}
		status := ExtPending
		switch item.Status {
		case 1, 200:
			status = ExtPublished
		case 2, 400:
			status = ExtRejected
		}
		if err := s.applyExternalStatusForProvider(providerID, rec.ID, &OrderStatusResult{
			Status: status, Detail: item.ResponseMessage, Message: item.ResponseMessage,
		}); err != nil {
			return err
		}
	}
	return nil
}

// decryptForm 校验 app_key + 解密入站回调 form,得到关联数组。
func (s *Service) decryptForm(providerID int64, form url.Values) (map[string]any, error) {
	row, err := s.creds.GetByID(providerID)
	if err == nil && row != nil && effectiveProtocol(row.Protocol, row.BaseURL) == ProtocolChaojimeijieV2 {
		return nil, errors.New("回调协议不匹配")
	}
	appKey, _, err := s.creds.getPlain(row, err)
	if err != nil {
		// 凭证解密失败(如主密钥变更导致 app_key 密文无法解开)也会落到这里。
		return nil, fmt.Errorf("回调:读取凭证失败: %w", err)
	}
	// 与出站保持一致地容忍首尾空白:出站 normalizeAESKey 会截/补到 32 字节,凭证若带尾随
	// 空白/换行,出站照常可用,但入站若严格逐字节比较就会把所有回调误拒。故比较前双方各 TrimSpace。
	appKey = strings.TrimSpace(appKey)
	recvKey := strings.TrimSpace(form.Get("app_key"))
	if appKey == "" {
		return nil, errors.New("回调:凭证未配置")
	}
	if recvKey != appKey {
		// 记录长度 + md5 指纹前 8 位用于排查(判"两侧是否同一 key"与"空白差异"),不泄露任何明文字符。
		s.log.Warn("媒体广场回调 app_key 不匹配",
			zap.Int("stored_len", len(appKey)),
			zap.Int("recv_len", len(recvKey)),
			zap.String("stored_fp", keyFingerprint(appKey)),
			zap.String("recv_fp", keyFingerprint(recvKey)))
		return nil, errors.New("回调:app_key 不匹配")
	}
	return decryptCallback(appKey, form.Get("response"), form.Get("sign"))
}

// logCallbackErr 把回调方法返回的 error 统一落服务端日志(供各方法 defer 收口)。
// err 为 nil 时不记录。对外响应仍由 handler 统一回不透明文案,绝不泄露这里的细节。
func (s *Service) logCallbackErr(event string, err error) {
	if err == nil {
		return
	}
	fields := []zap.Field{zap.String("event", event), zap.Error(err)}
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.opaque {
		fields = append(fields, zap.String("upstream_code", apiErr.Code), zap.String("upstream_message", truncate(apiErr.Message, 500)))
	}
	s.log.Warn("媒体广场回调处理失败", fields...)
}

// onCallbackOrderMiss 处理"中心查不到该回调订单"的情形:
//   - 节点订单(customer_order_id≥1e9 命名空间):把解密后的状态(status+detail)入队 outbox,
//     节点经 /api/v1/node/media/callbacks 拉取并应用到本地订单(回调实时回流节点);
//   - 其余(测试/已删订单):仅记日志。
//
// 两种都按成功 ack(return nil),避免供应商侧持续 processing failed + 风暴重试。入队失败也不回退
// 给供应商(节点懒轮询 getOrderStatus 仍兜底),仅记日志。
func (s *Service) onCallbackOrderMiss(providerID int64, event string, recID int64, st *OrderStatusResult) error {
	if recID >= nodeOrderNamespaceBase {
		licenseID := recID / nodeOrderNamespaceBase
		localID := recID % nodeOrderNamespaceBase
		if err := s.enqueueNodeCallback(providerID, licenseID, localID, event, st); err != nil {
			s.log.Warn("媒体广场回调:节点事件入队失败(节点将靠轮询兜底)",
				zap.String("event", event), zap.Int64("license_id", licenseID),
				zap.Int64("node_local_order_id", localID), zap.Error(err))
			return nil
		}
		s.log.Info("媒体广场回调:节点订单事件已入队转发",
			zap.String("event", event), zap.Int64("license_id", licenseID),
			zap.Int64("node_local_order_id", localID), zap.Int("status", st.Status))
		return nil
	}
	s.log.Warn("媒体广场回调:订单不存在,已 ack(测试/已删订单)",
		zap.String("event", event), zap.Int64("customer_order_id", recID))
	return nil
}

// keyFingerprint 返回密钥的 md5 指纹前 8 位,用于日志里判别"两侧是否同一 key"而不泄露任何明文字符。
func keyFingerprint(s string) string {
	if s == "" {
		return ""
	}
	return md5Hex(s)[:8]
}

// NotifyResourceChange 资源批量变更通知(update_batch_resource_url)。
//
// 回调携带完整资源属性,直接 upsert(避免在营业时段再次触发 syncResource 被上游拒绝)。
// 兼容单条与数组两种形态。
func (s *Service) NotifyResourceChange(ctx context.Context, providerID int64, form url.Values) (err error) {
	defer func() { s.logCallbackErr("resource", err) }()
	m, err := s.decryptForm(providerID, form)
	if err != nil {
		return err
	}
	localErr := func() error {
		provider, localErr := s.creds.ViewByID(providerID)
		if localErr != nil {
			return localErr
		}
		if provider == nil || !provider.Enabled {
			return nil // 停用平台停止 GEO 资源增量同步，但已启用的共享账号转发仍继续。
		}
		maps := extractResourceMaps(m)
		if len(maps) == 0 {
			return errors.New("回调资源变更:无资源数据")
		}
		batch := make([]Resource, 0, len(maps))
		for _, rm := range maps {
			modelID := int(mapInt64(rm, "model_id"))
			if !IsSupportedModel(modelID) {
				continue // 短视频/代写等本期不接入的类型直接忽略
			}
			r := mapResource(modelID, rm)
			r.ProviderID = providerID
			batch = append(batch, r)
		}
		if len(batch) == 0 {
			return nil
		}
		_, localErr = s.repo.upsert(batch)
		return localErr
	}()

	// 验签解密成功后，无论 GEO 本地投影是否成功都尝试转发；任一侧失败均让上游重试。
	relayErr := s.forwardCallback(ctx, providerID, callbackEventResource, form, false)
	return errors.Join(localErr, relayErr)
}

// extractResourceMaps 从解密数据里取出 1~N 个资源 map。
//
// 单条:{id, model_id, ...} 直接用;数组:{"0":{...},"1":{...}} 取各子 map。
func extractResourceMaps(m map[string]any) []map[string]any {
	if _, ok := m["id"]; ok {
		return []map[string]any{m}
	}
	out := make([]map[string]any, 0, len(m))
	for _, v := range m {
		if child, ok := v.(map[string]any); ok {
			out = append(out, child)
		}
	}
	return out
}

// NotifyOrderProgress 稿件安排进度通知(return_order_progress)。
//
// order_progress:0 未安排(待安排) / 1 已安排。
func (s *Service) NotifyOrderProgress(ctx context.Context, providerID int64, form url.Values) (err error) {
	defer func() { s.logCallbackErr("order_progress", err) }()
	m, err := s.decryptForm(providerID, form)
	if err != nil {
		return err
	}
	destination, err := classifyCallbackOrderReference(m["customer_order_id"])
	if err != nil {
		return err
	}
	if destination == callbackDestinationRelay {
		return s.forwardCallback(ctx, providerID, callbackEventOrderProgress, form, true)
	}
	recID := mapInt64(m, "customer_order_id")
	if recID <= 0 {
		return errors.New("回调安排进度:缺少 customer_order_id")
	}
	status := ExtPending
	if mapInt64(m, "order_progress") == 1 {
		status = ExtArranged
	}
	st := &OrderStatusResult{Status: status}
	if aerr := s.applyExternalStatusForProvider(providerID, recID, st); aerr != nil {
		if errors.Is(aerr, gorm.ErrRecordNotFound) {
			return s.onCallbackOrderMiss(providerID, "order_progress", recID, st)
		}
		return aerr
	}
	return nil
}

// NotifyReceipt 稿件回执通知(get_return_info_url)。return_info=回链。
func (s *Service) NotifyReceipt(ctx context.Context, providerID int64, form url.Values) (err error) {
	defer func() { s.logCallbackErr("receipt", err) }()
	m, err := s.decryptForm(providerID, form)
	if err != nil {
		return err
	}
	destination, err := classifyCallbackOrderReference(m["customer_order_id"])
	if err != nil {
		return err
	}
	if destination == callbackDestinationRelay {
		return s.forwardCallback(ctx, providerID, callbackEventReceipt, form, true)
	}
	recID := mapInt64(m, "customer_order_id")
	if recID <= 0 {
		return errors.New("回调回执:缺少 customer_order_id")
	}
	st := &OrderStatusResult{Status: ExtPublished, Detail: mapStr(m, "return_info")}
	if aerr := s.applyExternalStatusForProvider(providerID, recID, st); aerr != nil {
		if errors.Is(aerr, gorm.ErrRecordNotFound) {
			return s.onCallbackOrderMiss(providerID, "receipt", recID, st)
		}
		return aerr
	}
	return nil
}

// NotifyRefundFinal 退单终审通知(decreet_order_url)。type:1 退款,2 拒绝退款。
func (s *Service) NotifyRefundFinal(ctx context.Context, providerID int64, form url.Values) (err error) {
	defer func() { s.logCallbackErr("refund", err) }()
	m, err := s.decryptForm(providerID, form)
	if err != nil {
		return err
	}
	destination, err := classifyCallbackOrderReference(m["customer_order_id"])
	if err != nil {
		return err
	}
	if destination == callbackDestinationRelay {
		return s.forwardCallback(ctx, providerID, callbackEventRefund, form, true)
	}
	recID := mapInt64(m, "customer_order_id")
	if recID <= 0 {
		return errors.New("回调退单终审:缺少 customer_order_id")
	}
	if mapInt64(m, "type") == 1 {
		// 同意退款 → 标退稿 + 退款冲销。
		st := &OrderStatusResult{Status: ExtRejected, Detail: mapStr(m, "refund_reason")}
		if aerr := s.applyExternalStatusForProvider(providerID, recID, st); aerr != nil {
			if errors.Is(aerr, gorm.ErrRecordNotFound) {
				return s.onCallbackOrderMiss(providerID, "refund", recID, st)
			}
			return aerr
		}
		return nil
	}
	// 拒绝退款:记录原因,订单回到"已安排/发布中",由后续状态同步覆盖。
	s.log.Info("media-square: refund rejected by upstream",
		zap.Int64("record_id", recID), zap.String("reason", mapStr(m, "refund_reason")))
	st := &OrderStatusResult{Status: ExtArranged}
	if aerr := s.applyExternalStatusForProvider(providerID, recID, st); aerr != nil {
		if errors.Is(aerr, gorm.ErrRecordNotFound) {
			return s.onCallbackOrderMiss(providerID, "refund", recID, st)
		}
		return aerr
	}
	return nil
}

// NotifyRewriteMessage 上游改稿留言/状态通知(order_rewrite_url)。
func (s *Service) NotifyRewriteMessage(ctx context.Context, providerID int64, form url.Values) (err error) {
	defer func() { s.logCallbackErr("rewrite", err) }()
	m, err := s.decryptForm(providerID, form)
	if err != nil {
		return err
	}
	destination, err := classifyCallbackOrderReference(m["order_id"])
	if err != nil {
		return err
	}
	if destination == callbackDestinationRelay {
		return s.forwardCallback(ctx, providerID, callbackEventRewrite, form, true)
	}
	recID := mapInt64(m, "order_id")
	if recID <= 0 {
		return errors.New("回调改稿留言:缺少 order_id")
	}
	rec, ok, providerOK := s.recordTenantForProvider(providerID, recID)
	if ok && !providerOK {
		return errors.New("回调平台与订单平台不匹配")
	}
	if !ok {
		// 节点订单(命名空间 order_id)→ 入队转发(detail=留言);否则记日志。均 ack。
		return s.onCallbackOrderMiss(providerID, "rewrite", recID, &OrderStatusResult{Detail: mapStr(m, "message")})
	}
	s.appendRewrite(recID, rec, RewriteIn, RewriteKindMessage, mapStr(m, "message"))
	return nil
}

// NotifyRewriteResult 上游改稿结果通知(get_rewrite_result_url)。type:1 同意,2 拒绝。
func (s *Service) NotifyRewriteResult(ctx context.Context, providerID int64, form url.Values) (err error) {
	defer func() { s.logCallbackErr("rewrite_result", err) }()
	m, err := s.decryptForm(providerID, form)
	if err != nil {
		return err
	}
	destination, err := classifyCallbackOrderReference(m["order_id"])
	if err != nil {
		return err
	}
	if destination == callbackDestinationRelay {
		return s.forwardCallback(ctx, providerID, callbackEventRewriteResult, form, true)
	}
	recID := mapInt64(m, "order_id")
	if recID <= 0 {
		return errors.New("回调改稿结果:缺少 order_id")
	}
	rec, ok, providerOK := s.recordTenantForProvider(providerID, recID)
	if ok && !providerOK {
		return errors.New("回调平台与订单平台不匹配")
	}
	if !ok {
		// 节点订单(命名空间 order_id)→ 入队转发(status=type:1同意/2拒绝);否则记日志。均 ack。
		return s.onCallbackOrderMiss(providerID, "rewrite_result", recID, &OrderStatusResult{Status: int(mapInt64(m, "type"))})
	}
	content := "上游已同意改稿"
	st := "agreed"
	if mapInt64(m, "type") == 2 {
		content = "上游已拒绝改稿"
		st = "rejected"
	}
	s.appendRewrite(recID, rec, RewriteIn, RewriteKindResult, content)
	s.updateRewriteStatus(recID, st)
	return nil
}

// recordTenant 取订单的 tenant_id(校验存在性)。
func (s *Service) recordTenant(recordID int64) (int64, bool) {
	tenantID, ok, _ := s.recordTenantForProvider(0, recordID)
	return tenantID, ok
}

func (s *Service) recordTenantForProvider(providerID, recordID int64) (int64, bool, bool) {
	var rec publish.Record
	if err := s.db.Where("id = ? AND platform_code = ?", recordID, PlatformCode).First(&rec).Error; err != nil {
		return 0, false, false
	}
	if providerID > 0 {
		var extra OrderExtra
		_ = json.Unmarshal(rec.Extra, &extra)
		matches, err := s.providerMatchesOrderSnapshot(context.Background(), providerID, extra.ProviderID)
		if err != nil || !matches {
			return rec.TenantID, true, false
		}
	}
	return rec.TenantID, true, true
}
