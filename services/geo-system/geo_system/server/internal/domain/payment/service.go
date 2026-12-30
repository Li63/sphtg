package payment

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

var (
	ErrInvalidAmount   = errors.New("payment: amount must be positive")
	ErrUnknownChannel  = errors.New("payment: unknown channel")
	ErrChannelDisabled = errors.New("payment: channel disabled or not configured")
	ErrOrderNotFound   = errors.New("payment: recharge order not found")
	ErrAmountMismatch  = errors.New("payment: notify amount mismatch")
	// ErrRechargeDisabled 企业「充值下单」开关(organizations.recharge_enabled)关闭时拒绝下单。
	ErrRechargeDisabled = errors.New("payment: 该企业的自助充值已被关闭")
)

// providerFactories 通道 code → 构造函数。各通道实现注册到这里。
// 注:用「显式注册」而非 init(),便于 grep 出已接入哪些通道、且不引入隐式副作用。
var providerFactories = map[string]func(cfg map[string]string) (Provider, error){
	ChannelYipay:    newYipayProvider,
	ChannelAlipay:   newAlipayProvider,
	ChannelWechat:   newWechatProvider,
	ChannelUnionpay: newUnionpayProvider,
}

// Service 支付域服务。
type Service struct {
	db      *gorm.DB
	cipher  *crypto.Cipher
	wallet  *wallet.Service
	baseURL string // 平台对外基址(拼回调 URL),来自 cfg.Site.URL
	log     *zap.Logger

	mu        sync.RWMutex
	providers map[string]Provider // 已构造 provider 缓存;SaveChannel 时失效

	// rechargeGate 代理/节点级「名下客户自助充值入口」总闸(可空)。
	// 返回 false 表示该客户因其归属代理(中心:agent_recharge_enabled=0)或本节点
	// (node_recharge_off=true)统一关闭了自助充值而禁止下单。nil 或返回 true=放行。
	// 与企业自身 recharge_enabled 取「与」:两者皆允许才放行。app 层注入(见 SetRechargeGate)。
	rechargeGate func(tenantID int64) bool
}

// SetRechargeGate 注入代理/节点级充值总闸(见 rechargeGate 字段)。app 装配期调用一次。
func (s *Service) SetRechargeGate(fn func(tenantID int64) bool) { s.rechargeGate = fn }

// NewService 构造。baseURL 形如 https://geo.example.com(末尾斜杠会被裁掉)。
func NewService(db *gorm.DB, cipher *crypto.Cipher, w *wallet.Service, baseURL string, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		db:        db,
		cipher:    cipher,
		wallet:    w,
		baseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		log:       log,
		providers: map[string]Provider{},
	}
}

// ─── 通道配置(超管) ──────────────────────────────────────────────────────

// ChannelView 给 admin 列表用:不含任何密钥明文,只标注是否已配置。
type ChannelView struct {
	Code        string `json:"code"`
	DisplayName string `json:"display_name"`
	Enabled     bool   `json:"enabled"`
	Configured  bool   `json:"configured"`
}

// ListChannels 返回全部已支持通道(含未配置的),供 admin 配置页渲染固定列表。
func (s *Service) ListChannels() ([]ChannelView, error) {
	var rows []Channel
	if err := s.db.Find(&rows).Error; err != nil {
		return nil, err
	}
	byCode := make(map[string]Channel, len(rows))
	for _, r := range rows {
		byCode[r.Code] = r
	}
	out := make([]ChannelView, 0, len(AllChannelCodes))
	for _, code := range AllChannelCodes {
		v := ChannelView{Code: code, DisplayName: defaultChannelName(code)}
		if r, ok := byCode[code]; ok {
			v.Enabled = r.Enabled == 1
			v.Configured = strings.TrimSpace(r.ConfigCipher) != ""
			if r.DisplayName != "" {
				v.DisplayName = r.DisplayName
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// ListEnabledChannels 仅返回已启用且已配置的通道(给企业端选择充值方式)。
func (s *Service) ListEnabledChannels() ([]ChannelView, error) {
	all, err := s.ListChannels()
	if err != nil {
		return nil, err
	}
	out := make([]ChannelView, 0, len(all))
	for _, c := range all {
		if c.Enabled && c.Configured {
			out = append(out, c)
		}
	}
	return out, nil
}

// ─── 支付方式 → 通道 路由 ─────────────────────────────────────────────────

// MethodView 给企业端展示的可用支付方式。
type MethodView struct {
	Method      string `json:"method"`
	DisplayName string `json:"display_name"`
	Channel     string `json:"channel"`
}

// ListMethodRoutes 返回全部支付方式的路由(含未配置的,给 admin 配置页)。
func (s *Service) ListMethodRoutes() ([]MethodRoute, error) {
	var rows []MethodRoute
	if err := s.db.Find(&rows).Error; err != nil {
		return nil, err
	}
	byM := make(map[string]MethodRoute, len(rows))
	for _, r := range rows {
		byM[r.Method] = r
	}
	out := make([]MethodRoute, 0, len(AllMethods))
	for _, m := range AllMethods {
		if r, ok := byM[m]; ok {
			out = append(out, r)
		} else {
			out = append(out, MethodRoute{Method: m})
		}
	}
	return out, nil
}

// SaveMethodRoute upsert 一个支付方式的路由(走哪个通道 + 是否启用)。
func (s *Service) SaveMethodRoute(method string, enabled bool, channel string) error {
	if !isKnownMethod(method) {
		return errors.New("unknown method")
	}
	if channel != "" && !isKnownChannel(channel) {
		return ErrUnknownChannel
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "method"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "channel", "updated_at"}),
	}).Create(&MethodRoute{Method: method, Enabled: boolToInt(enabled), Channel: channel}).Error
}

// ResolveMethodChannel 解析支付方式应走的通道;未启用/未配置返回错误。
func (s *Service) ResolveMethodChannel(method string) (string, error) {
	var r MethodRoute
	if err := s.db.Where("method = ?", method).First(&r).Error; err != nil {
		return "", ErrChannelDisabled
	}
	if r.Enabled != 1 || strings.TrimSpace(r.Channel) == "" {
		return "", ErrChannelDisabled
	}
	return r.Channel, nil
}

// ListEnabledMethods 返回可用支付方式(已启用且其路由通道已启用并配置好)。
func (s *Service) ListEnabledMethods() ([]MethodView, error) {
	routes, err := s.ListMethodRoutes()
	if err != nil {
		return nil, err
	}
	chans, err := s.ListChannels()
	if err != nil {
		return nil, err
	}
	chOK := make(map[string]bool, len(chans))
	for _, c := range chans {
		if c.Enabled && c.Configured {
			chOK[c.Code] = true
		}
	}
	out := make([]MethodView, 0, len(routes))
	for _, r := range routes {
		if r.Enabled == 1 && r.Channel != "" && chOK[r.Channel] {
			out = append(out, MethodView{Method: r.Method, DisplayName: defaultMethodName(r.Method), Channel: r.Channel})
		}
	}
	return out, nil
}

func isKnownMethod(m string) bool {
	return slices.Contains(AllMethods, m)
}

// SaveChannel 保存通道配置。config 是该通道的明文配置(商户号/密钥/证书等),
// 整体 JSON 加密存 config_cipher。config 为 nil 时只更新 enabled/display_name(不动密钥)。
func (s *Service) SaveChannel(code, displayName string, enabled bool, config map[string]string) error {
	if _, ok := providerFactories[code]; !ok {
		// 允许保存未实现通道的占位配置?否 —— 杜绝配置了点不通的通道。
		if !isKnownChannel(code) {
			return ErrUnknownChannel
		}
	}
	updates := map[string]any{
		"display_name": displayName,
		"enabled":      boolToInt(enabled),
		"updated_at":   time.Now(),
	}
	if config != nil {
		raw, err := json.Marshal(config)
		if err != nil {
			return err
		}
		cipher, err := s.cipher.Encrypt(raw)
		if err != nil {
			return err
		}
		updates["config_cipher"] = cipher
	}

	res := s.db.Model(&Channel{}).Where("code = ?", code).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		row := &Channel{Code: code, DisplayName: displayName, Enabled: boolToInt(enabled)}
		if config != nil {
			raw, _ := json.Marshal(config)
			cipher, err := s.cipher.Encrypt(raw)
			if err != nil {
				return err
			}
			row.ConfigCipher = cipher
		}
		if err := s.db.Create(row).Error; err != nil {
			return err
		}
	}
	s.invalidateProvider(code)
	return nil
}

// getProvider 取(并缓存)指定 code 的 provider:必须 enabled 且已配置。
func (s *Service) getProvider(code string) (Provider, error) {
	s.mu.RLock()
	if p, ok := s.providers[code]; ok {
		s.mu.RUnlock()
		return p, nil
	}
	s.mu.RUnlock()

	factory, ok := providerFactories[code]
	if !ok {
		return nil, ErrUnknownChannel
	}
	var ch Channel
	if err := s.db.Where("code = ?", code).First(&ch).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrChannelDisabled
		}
		return nil, err
	}
	if ch.Enabled != 1 || strings.TrimSpace(ch.ConfigCipher) == "" {
		return nil, ErrChannelDisabled
	}
	raw, err := s.cipher.Decrypt(ch.ConfigCipher)
	if err != nil {
		return nil, fmt.Errorf("decrypt channel config: %w", err)
	}
	cfg := map[string]string{}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse channel config: %w", err)
	}
	p, err := factory(cfg)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.providers[code] = p
	s.mu.Unlock()
	return p, nil
}

func (s *Service) invalidateProvider(code string) {
	s.mu.Lock()
	delete(s.providers, code)
	s.mu.Unlock()
}

// ─── 充值 ─────────────────────────────────────────────────────────────────

// rechargeOrderTTL 充值订单/二维码有效期。
// 微信 Native code_url 上限 2 小时,但收银台用更短倒计时引导用户尽快支付、过期可一键刷新重下单;
// 下单时把该有效期对应的「最后可支付时刻」下发给通道(time_expire),并落库 expire_at。
const rechargeOrderTTL = 10 * time.Minute

// rechargeEnabled 判定某企业当前能否自助充值下单。两道闸取「与」:
//  1. 企业自身「充值下单」开关(organizations.recharge_enabled,迁移 0131,默认 1) —— 超管/节点逐企业控制(直属客户);
//  2. 归属代理 / 本节点的级总闸(rechargeGate,迁移 0148) —— 中心代理 agent_recharge_enabled / 节点 node_recharge_off,
//     代理统一管控其名下【全部】客户(下单时动态判定,对已有/新客户即时生效)。
// 跨表只读查询(不 import tenant,避免 import 环);组织不存在(agent/platform 自充值)放行,真实 DB 错误向上抛。
func (s *Service) rechargeEnabled(tenantID int64) (bool, error) {
	var row struct{ RechargeEnabled int8 }
	// 仅 enterprise 行受此开关约束;agent/platform 行查不到→放行(代理给自己充值不被误伤,显式契约;也不过总闸)。
	err := s.db.Table("organizations").Select("recharge_enabled").
		Where("id = ? AND org_type = ?", tenantID, "enterprise").Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return true, nil
		}
		return false, err
	}
	if row.RechargeEnabled == 0 {
		return false, nil // 企业自身被超管/节点关闭
	}
	// 代理/节点级总闸:归属代理或本节点统一关闭名下客户充值入口时拦下(best-effort,读不到按放行)。
	if s.rechargeGate != nil && !s.rechargeGate(tenantID) {
		return false, nil
	}
	return true, nil
}

// CreateRecharge 发起一笔充值:落 pending 订单 → 调通道下单 → 回写 pay_url。
func (s *Service) CreateRecharge(tenantID, userID, amountCents int64, method, clientIP string) (*RechargeOrder, error) {
	if amountCents <= 0 {
		return nil, ErrInvalidAmount
	}
	// 「充值下单」开关门禁(唯一下单入口,防绕过任何 HTTP 路径)。
	if ok, err := s.rechargeEnabled(tenantID); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrRechargeDisabled
	}
	channel, err := s.ResolveMethodChannel(method)
	if err != nil {
		return nil, err
	}
	prov, err := s.getProvider(channel)
	if err != nil {
		return nil, err
	}
	expireAt := time.Now().Add(rechargeOrderTTL)
	order := &RechargeOrder{
		OrderNo:     genOrderNo(),
		TenantID:    tenantID,
		UserID:      userID,
		AmountCents: amountCents,
		Channel:     channel,
		Method:      method,
		Status:      StatusPending,
		ExpireAt:    &expireAt,
	}
	if err := s.db.Create(order).Error; err != nil {
		return nil, err
	}
	res, err := prov.CreatePay(PayContext{
		OrderNo:     order.OrderNo,
		AmountCents: amountCents,
		Subject:     "账户充值",
		Method:      method,
		NotifyURL:   s.notifyURL(channel),
		ReturnURL:   s.baseURL + "/portal/wallet",
		ClientIP:    clientIP,
		TimeExpire:  expireAt,
	})
	if err != nil {
		// 下单失败:标记订单 failed,返回错误。
		s.db.Model(&RechargeOrder{}).Where("id = ?", order.ID).
			Updates(map[string]any{"status": StatusFailed, "updated_at": time.Now()})
		return nil, err
	}
	order.PayURL = res.PayURL
	order.FormHTML = res.FormHTML // 透传(银联自动提交表单),不入库
	order.ProviderOrderNo = res.ProviderOrderNo
	s.db.Model(&RechargeOrder{}).Where("id = ?", order.ID).Updates(map[string]any{
		"pay_url":           res.PayURL,
		"provider_order_no": res.ProviderOrderNo,
		"updated_at":        time.Now(),
	})
	return order, nil
}

// HandleNotify 处理第三方异步回调:验签 → 校验金额 → 幂等入账。
// 返回应答给第三方的 ackBody;返回 error 时调用方应回失败/不应答。
func (s *Service) HandleNotify(channel string, r *http.Request) (string, error) {
	prov, err := s.getProvider(channel)
	if err != nil {
		return "", err
	}
	result, ackBody, err := prov.VerifyNotify(r)
	if err != nil {
		return "", err
	}
	if !result.Success {
		// 验签通过但非成功状态(如关闭/退款通知):仅应答,不入账。
		return ackBody, nil
	}

	var order RechargeOrder
	if err := s.db.Where("order_no = ?", result.OrderNo).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrOrderNotFound
		}
		return "", err
	}
	// 金额一致性校验(防篡改):回调金额必须等于订单金额。
	if result.AmountCents != order.AmountCents {
		s.log.Warn("payment notify amount mismatch",
			zap.String("order_no", order.OrderNo),
			zap.Int64("order", order.AmountCents),
			zap.Int64("notify", result.AmountCents))
		return "", ErrAmountMismatch
	}
	if err := s.applyPaid(&order, result.ProviderOrderNo, result.Raw); err != nil {
		return "", err
	}
	return ackBody, nil
}

// applyPaid 幂等入账(回调与主动查单共用的唯一入账出口)。
//
// 同一事务内「订单 (pending|expired)→paid 条件 UPDATE + 钱包 Deposit」:条件 UPDATE 的 RowsAffected==1
// 才入账,重复(回调重投 / 回调与查单都到 / 查单多次命中)命中 0 行即幂等跳过,保证只加一次钱。
//
// 为何接受 expired:本地倒计时 / sweeper 可能已把单标 expired(纯 UI/对账用途),但支付是否成功以第三方为权威——
// 只要第三方回调/查单返回成功,就必须照常入账,绝不因本地猜测「已过期」而吞掉用户已付的钱。
// 调用方须在调用前完成金额一致性校验。
func (s *Service) applyPaid(order *RechargeOrder, providerOrderNo, raw string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		res := tx.Model(&RechargeOrder{}).
			Where("order_no = ? AND status IN ?", order.OrderNo, []string{StatusPending, StatusExpired}).
			Updates(map[string]any{
				"status":            StatusPaid,
				"provider_order_no": providerOrderNo,
				"notify_raw":        truncate(raw, 60000),
				"paid_at":           now,
				"updated_at":        now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil // 已处理过,幂等跳过
		}
		_, e := s.wallet.DepositTx(tx, wallet.TxnInput{
			TenantID:   order.TenantID,
			Cents:      order.AmountCents,
			BizType:    wallet.BizRecharge,
			RefType:    "recharge_order",
			RefID:      order.ID,
			OperatorID: order.UserID,
			Memo:       fmt.Sprintf("充值入账(%s,订单 %s)", order.Channel, order.OrderNo),
		})
		return e
	})
}

// SyncOrder 主动查单兜底:由「我已完成支付」按钮或 sweeper 触发,向通道查订单真实状态。
// 查到成功 → 走 applyPaid(与回调同一出口)入账;仍未支付且已过本地 expire_at → 置 expired。
// tenantID>0 强制租户隔离(用户触发);=0 不限(管理/对账)。返回查后最新订单。
func (s *Service) SyncOrder(tenantID int64, orderNo string) (*RechargeOrder, error) {
	order, err := s.GetOrder(tenantID, orderNo)
	if err != nil {
		return nil, err
	}
	// pending 与「已过期」都继续主动查单:expired→paid 是回调丢失时的兜底(applyPaid 接受 expired→paid),
	// 若只在 pending 查、expired 一律早返回,则订单一旦被本地置过期就再不会被查单驱动入账,纵深防御出现缺口。
	// 只有 paid/failed 这种真终态才直接返回。
	if order.Status != StatusPending && order.Status != StatusExpired {
		return order, nil
	}
	s.syncPendingOrder(order)
	return s.GetOrder(tenantID, orderNo) // 重新读最新状态返回
}

// syncPendingOrder 对单笔 pending 订单做一次「主动查单 + 必要时置过期」。失败仅记日志、不抛错。
func (s *Service) syncPendingOrder(order *RechargeOrder) {
	prov, err := s.getProvider(order.Channel)
	if err != nil {
		s.maybeExpire(order) // 通道未配置/停用:仅按本地过期处理
		return
	}
	q, ok := prov.(OrderQuerier)
	if !ok {
		s.maybeExpire(order) // 通道不支持查单:仅按本地过期处理
		return
	}
	res, err := q.QueryOrder(order.OrderNo)
	if err != nil {
		s.log.Warn("payment query order failed", zap.String("order_no", order.OrderNo), zap.Error(err))
		s.maybeExpire(order)
		return
	}
	if res.Success {
		// 金额一致性校验(与回调同口径),不符绝不入账。
		if res.AmountCents != order.AmountCents {
			s.log.Warn("payment query amount mismatch",
				zap.String("order_no", order.OrderNo),
				zap.Int64("order", order.AmountCents),
				zap.Int64("query", res.AmountCents))
			return
		}
		if err := s.applyPaid(order, res.ProviderOrderNo, res.Raw); err != nil {
			s.log.Warn("payment query apply paid failed", zap.String("order_no", order.OrderNo), zap.Error(err))
		}
		return
	}
	s.maybeExpire(order)
}

// maybeExpire 订单已过 expire_at 且仍 pending → 置 expired(条件 UPDATE,不误伤已 paid)。
// 不主动调第三方关单:下单已下发 time_expire,第三方到点自行拒付;且 applyPaid 接受 expired→paid,
// 即便置过期后第三方仍来成功通知也照常入账。故本地置过期是纯 UI/对账用途,零资金风险。
func (s *Service) maybeExpire(order *RechargeOrder) {
	if order.ExpireAt == nil || time.Now().Before(*order.ExpireAt) {
		return
	}
	s.db.Model(&RechargeOrder{}).
		Where("order_no = ? AND status = ?", order.OrderNo, StatusPending).
		Updates(map[string]any{"status": StatusExpired, "updated_at": time.Now()})
}

// SweepPendingOrders sweeper:周期兜底回调丢失 + 收口过期订单。仅中心(配了通道)实质生效。
//  1. 对「创建超过宽限期(给回调先到)、近 2h 内」的【pending 与 expired】单逐笔主动查单:成功入账 / 未付且过期则置 expired;
//     纳入 expired 是关键——本地置过期纯属 UI/对账,支付是否成功以第三方为权威,近期过期单须继续查单,
//     才能在「付款压线成功 + 回调丢失」时靠查单把 expired→paid 入账(applyPaid 接受 expired→paid)。
//     时间窗:付款只可能在 time_expire(下单+10min)前成功,故 90s~2h 的查单窗远覆盖任何可成功的付款;2h 后放弃逐笔查,
//     交由微信回调最长 24h 重投兜底,避免对大量「永不支付」的废单无限查单浪费/触发查单限频。
//  2. 收口:任何已过 expire_at 仍 pending 的单(含查单失败漏网的)统一置 expired。
func (s *Service) SweepPendingOrders() {
	now := time.Now()
	graceFloor := now.Add(-90 * time.Second) // 新单给回调 90s 先到,避免抢在回调前空查第三方
	recoveryFloor := now.Add(-2 * time.Hour) // 近 2h 内未决单(含已过期)持续查单兜底;更老的废单不再逐笔查,靠回调重投
	var orders []RechargeOrder
	if err := s.db.
		Where("status IN ? AND created_at < ? AND created_at > ?",
			[]string{StatusPending, StatusExpired}, graceFloor, recoveryFloor).
		Order("id ASC").Limit(200).Find(&orders).Error; err != nil {
		s.log.Warn("payment sweep query failed", zap.Error(err))
		return
	}
	for i := range orders {
		s.syncPendingOrder(&orders[i])
	}
	// 收口:已过期仍 pending 的统一置 expired(仍在上面的回收窗口内会继续被查单,故 expired→paid 兜底不丢)。
	s.db.Model(&RechargeOrder{}).
		Where("status = ? AND expire_at IS NOT NULL AND expire_at < ?", StatusPending, now).
		Updates(map[string]any{"status": StatusExpired, "updated_at": now})
}

// GetOrder 查单。tenantID>0 时强制按租户隔离;=0 表示 admin 不限租户。
func (s *Service) GetOrder(tenantID int64, orderNo string) (*RechargeOrder, error) {
	q := s.db.Where("order_no = ?", orderNo)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	var o RechargeOrder
	if err := q.First(&o).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrOrderNotFound
		}
		return nil, err
	}
	return &o, nil
}

// ListOrders 订单分页。tenantID>0 按租户;=0 为 admin 全量。
func (s *Service) ListOrders(tenantID int64, page, pageSize int) ([]RechargeOrder, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	q := s.db.Model(&RechargeOrder{})
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []RechargeOrder
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (s *Service) notifyURL(channel string) string {
	return s.baseURL + "/api/v1/public/payment/notify/" + channel
}

// ─── helpers ────────────────────────────────────────────────────────────

func genOrderNo() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "RC" + time.Now().Format("20060102150405") + hex.EncodeToString(b)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isKnownChannel(code string) bool {
	return slices.Contains(AllChannelCodes, code)
}

func defaultChannelName(code string) string {
	switch code {
	case ChannelYipay:
		return "易支付"
	case ChannelWechat:
		return "微信支付"
	case ChannelAlipay:
		return "支付宝"
	case ChannelUnionpay:
		return "银联"
	}
	return code
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
