package credit

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

// system_settings(billing 分类)配置项。
const (
	SettingsCategory = "billing"

	// KeyCreditsPerYuan 兑换比例:1 元余额可兑换多少算力值。
	// 默认 1000(即充 1 元到账 1000 算力值);超管可在系统设置里调。
	KeyCreditsPerYuan     = "credits_per_yuan"
	defaultCreditsPerYuan = 1000
	// maxCreditsPerYuan 兑换比例上界:防超管误填极大值导致折算时 int64 乘法溢出。
	maxCreditsPerYuan = 1_000_000

	// KeyNewOrgGiftCredits 新企业创建时由平台默认赠送的算力值;0=不赠送。
	KeyNewOrgGiftCredits     = "new_org_gift_credits"
	defaultNewOrgGiftCredits = 5000
	KeyVideoCreditsPerSecond = "video_credits_per_second"
)

// BillingSettings 在 server 启动期由 app.go 注册到 system_settings(默认值,已存在保留旧值)。
func BillingSettings() []systemsettings.Spec {
	return []systemsettings.Spec{
		{
			Category: SettingsCategory,
			Key:      KeyCreditsPerYuan,
			Label:    "算力值兑换比例(每元)",
			Type:     "int",
			Default:  strconv.Itoa(defaultCreditsPerYuan),
			Description: "算力值兑换比例:1 元余额可兑换的算力值数量。默认 1000(充 1 元到账 1000 算力值)。" +
				"改动后请到「计费定价」页核对各动作消耗的算力值档位,使其与新比例匹配。",
		},
		{
			Category:    SettingsCategory,
			Key:         KeyNewOrgGiftCredits,
			Label:       "新企业赠送算力值",
			Type:        "int",
			Default:     strconv.Itoa(defaultNewOrgGiftCredits),
			Description: "新企业(超管新建 / 代理新建 / 自助注册)创建时由平台默认赠送的算力值;0 = 不赠送。",
		},
		{
			Category:    SettingsCategory,
			Key:         KeyVideoCreditsPerSecond,
			Label:       "短视频每秒算力值",
			Type:        "int",
			Default:     "0",
			Description: "直属企业生成短视频时按最终成片时长计费;不足一秒进一秒。0 表示未启用。",
		},
	}
}

var (
	// ErrInvalidAmount 数量必须为正。
	ErrInvalidAmount = errors.New("credit: amount must be positive")
	// ErrInsufficientCredits 算力值不足。
	ErrInsufficientCredits = errors.New("credit: insufficient credits")
	// ErrBuyDisabledOnNode 节点形态禁止本地「余额→算力」自助兑换:该操作只动客户本地两本账,不同步代理
	// 预扣池(pool_cents 应↓、pool_credits 应↑),会破坏「池==Σ客户本地」不变式并跨客户串池。节点客户的
	// 算力应由代理从预扣池授予(NodeGrantToCustomer→ReserveNodePrepaid,正确扣代理额度)。
	ErrBuyDisabledOnNode = errors.New("credit: 节点形态请由代理为客户充值算力,暂不支持余额自助兑换")
	// ErrExchangeDisabled 企业「余额兑换算力」开关(organizations.credit_exchange_enabled)关闭时拒绝兑换。
	ErrExchangeDisabled = errors.New("credit: 该企业的余额兑换算力已被关闭")
)

// exchangeEnabled 读企业「余额兑换算力」开关(organizations.credit_exchange_enabled)。
// 跨表只读查询(不 import tenant,避免 import 环);列由迁移 0131 保证存在、默认 1。
// 组织不存在(理论不应发生)放行;真实 DB 错误向上抛。
func (s *Service) exchangeEnabled(tenantID int64) (bool, error) {
	var row struct{ CreditExchangeEnabled int8 }
	// 仅 enterprise 行受此开关约束;agent/platform 行查不到→放行(显式契约,代理自买算力不被误伤)。
	err := s.db.Table("organizations").Select("credit_exchange_enabled").
		Where("id = ? AND org_type = ?", tenantID, "enterprise").Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return true, nil
		}
		return false, err
	}
	if row.CreditExchangeEnabled == 0 {
		return false, nil
	}
	// 企业自身开关开 → 再叠加代理/节点级「兑换入口」总闸(迁移0151;与充值 payment.rechargeEnabled∧rechargeGate 对称)。
	if s.exchangeGate != nil && !s.exchangeGate(tenantID) {
		return false, nil
	}
	return true, nil
}

// Service 算力值服务。并发安全策略同 wallet(条件 UPDATE + RowsAffected)。
type Service struct {
	db       *gorm.DB
	wallet   *wallet.Service
	settings *systemsettings.Service
	log      *zap.Logger
	nodeMode bool // 节点形态:禁本地余额自助兑换算力(避免绕过代理预扣池),由 app 在启用 node 模式时置真。
	// exchangeGate 代理/节点级「名下客户余额兑换算力入口」总闸(app 装配期 SetExchangeGate 注入,可空):
	// 与企业自身 credit_exchange_enabled 取「与」,任一关闭即拒绝兑换。与 payment.rechargeGate 对称(迁移0151)。
	exchangeGate func(tenantID int64) bool
}

// NewService 构造。wallet 用于 BuyCredits 原子扣余额;settings 读固定兑换率。
func NewService(db *gorm.DB, w *wallet.Service, settings *systemsettings.Service, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{db: db, wallet: w, settings: settings, log: log}
}

// SetNodeMode 启用节点形态守卫(与 pricing.EnableNodeMode 同处接线):禁止 BuyCredits/BuyCreditsBySpend
// 本地自助兑换,杜绝客户绕过代理预扣池在本地凭空把余额换成算力造成串池。
func (s *Service) SetNodeMode(on bool) { s.nodeMode = on }

// SetExchangeGate 注入代理/节点级「名下客户余额兑换算力入口」总闸(迁移0151):与企业自身
// credit_exchange_enabled 取「与」。app 装配期与 pricing.SetExchangeGate 注入同一闭包,使中心/节点
// 两形态、兑换门禁与门户显示一致。传 nil 等价于无总闸(仅企业自身开关生效)。
func (s *Service) SetExchangeGate(fn func(tenantID int64) bool) { s.exchangeGate = fn }

// TxnInput 一次算力值变动的输入。Credits 始终为正,方向由方法决定。
type TxnInput struct {
	TenantID   int64
	Credits    int64
	BizType    string
	RefType    string
	RefID      int64
	OperatorID int64
	Memo       string
}

// CreditsPerYuan 当前兑换比例(1 元可兑换的算力值);非正时回落默认值。
func (s *Service) CreditsPerYuan() int64 {
	if s.settings == nil {
		return defaultCreditsPerYuan
	}
	n := int64(s.settings.Int(SettingsCategory, KeyCreditsPerYuan))
	if n <= 0 {
		return defaultCreditsPerYuan
	}
	if n > maxCreditsPerYuan {
		return maxCreditsPerYuan
	}
	return n
}

// CreditsToCents 把算力值折算成余额(分),用于分账估值与展示。四舍五入到分。
//
// 关系:1 元 = CreditsPerYuan 算力值 = 100 分 ⇒ 1 算力值 = 100/CreditsPerYuan 分。
// 说明:算力值消耗对客户按「算力值」精确计量,这里折算出的"分"仅用于分账明细与展示;
// 唯一真实的资金动作(代理分润入账)取本函数结果,且退款按存量(revenue_shares)反向冲销,
// 因此即便此处四舍五入,资金也不会凭空增减、对账自洽。
func (s *Service) CreditsToCents(credits int64) int64 {
	if credits <= 0 {
		return 0
	}
	cpy := s.CreditsPerYuan()
	return saturatingPositiveMulDiv(credits, 100, cpy/2, cpy)
}

// CentsToCredits 把余额(分)折算成可兑换的算力值,用于购买/兑换;向下取整(不多送)。
func (s *Service) CentsToCredits(cents int64) int64 {
	if cents <= 0 {
		return 0
	}
	return saturatingPositiveMulDiv(cents, s.CreditsPerYuan(), 0, 100)
}

// buyCostCents 购买 credits 个算力值所需余额(分);向上取整,避免按比例折算后少收。
func (s *Service) buyCostCents(credits int64) int64 {
	if credits <= 0 {
		return 0
	}
	cpy := s.CreditsPerYuan()
	return saturatingPositiveMulDiv(credits, 100, cpy-1, cpy)
}

// saturatingPositiveMulDiv computes (value*multiplier+rounding)/divisor without
// overflowing int64. Billing inputs are positive; a mathematically valid result
// that cannot be represented is clamped to MaxInt64 rather than wrapping into a
// small or negative amount that could undercharge a customer.
func saturatingPositiveMulDiv(value, multiplier, rounding, divisor int64) int64 {
	if value <= 0 || multiplier <= 0 || divisor <= 0 {
		return 0
	}
	var numerator big.Int
	numerator.Mul(big.NewInt(value), big.NewInt(multiplier))
	if rounding > 0 {
		numerator.Add(&numerator, big.NewInt(rounding))
	}
	numerator.Quo(&numerator, big.NewInt(divisor))
	if !numerator.IsInt64() {
		return int64(^uint64(0) >> 1)
	}
	return numerator.Int64()
}

// NewOrgGiftCredits 新企业默认赠送的算力值;负数视为 0。
func (s *Service) NewOrgGiftCredits() int64 {
	if s.settings == nil {
		return defaultNewOrgGiftCredits
	}
	g := int64(s.settings.Int(SettingsCategory, KeyNewOrgGiftCredits))
	if g < 0 {
		return 0
	}
	return g
}

// Get 返回租户算力值余量;无账户视为 0。
func (s *Service) Get(tenantID int64) (int64, error) {
	var b Balance
	err := s.db.Where("tenant_id = ?", tenantID).First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return b.Credits, nil
}

// CreditsByTenants 批量取多个租户算力值余量;缺账户的 id 不出现在 map 中(视为 0)。
func (s *Service) CreditsByTenants(ids []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []Balance
	if err := s.db.Where("tenant_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, b := range rows {
		out[b.TenantID] = b.Credits
	}
	return out, nil
}

// AddTx 在给定事务内入账算力值,返回变动后余量。
func (s *Service) AddTx(tx *gorm.DB, in TxnInput) (int64, error) {
	if in.Credits <= 0 {
		return 0, ErrInvalidAmount
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"credits": gorm.Expr("credits + ?", in.Credits),
			"version": gorm.Expr("version + 1"),
		}),
	}).Create(&Balance{TenantID: in.TenantID, Credits: in.Credits}).Error; err != nil {
		return 0, err
	}
	after, err := s.readCreditsTx(tx, in.TenantID)
	if err != nil {
		return 0, err
	}
	if err := s.writeTxn(tx, in, in.Credits, after); err != nil {
		return 0, err
	}
	return after, nil
}

// DeductTx 在给定事务内扣减算力值(防超扣),返回变动后余量。不足返回 ErrInsufficientCredits。
func (s *Service) DeductTx(tx *gorm.DB, in TxnInput) (int64, error) {
	if in.Credits <= 0 {
		return 0, ErrInvalidAmount
	}
	res := tx.Model(&Balance{}).
		Where("tenant_id = ? AND credits >= ?", in.TenantID, in.Credits).
		Updates(map[string]any{
			"credits": gorm.Expr("credits - ?", in.Credits),
			"version": gorm.Expr("version + 1"),
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrInsufficientCredits
	}
	after, err := s.readCreditsTx(tx, in.TenantID)
	if err != nil {
		return 0, err
	}
	if err := s.writeTxn(tx, in, -in.Credits, after); err != nil {
		return 0, err
	}
	return after, nil
}

// Add / Deduct:自带事务便捷版。
func (s *Service) Add(in TxnInput) (int64, error) {
	var after int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		a, e := s.AddTx(tx, in)
		after = a
		return e
	})
	return after, err
}

func (s *Service) Deduct(in TxnInput) (int64, error) {
	var after int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		a, e := s.DeductTx(tx, in)
		after = a
		return e
	})
	return after, err
}

// BuyCredits 用余额按固定兑换率购买算力值。
// 原子:同一事务内「扣余额 + 加算力值 + 双方流水」,任一失败整体回滚。
// 返回购买后的算力值余量与余额。余额不足返回 wallet.ErrInsufficientBalance。
func (s *Service) BuyCredits(tenantID, credits, operatorID int64) (creditsAfter, balanceAfter int64, err error) {
	if s.nodeMode {
		return 0, 0, ErrBuyDisabledOnNode
	}
	if credits <= 0 {
		return 0, 0, ErrInvalidAmount
	}
	// 「余额兑换算力」开关门禁(中心形态;node 形态由 pricing.BuyCreditsNode 各自门禁)。
	if ok, e := s.exchangeEnabled(tenantID); e != nil {
		return 0, 0, e
	} else if !ok {
		return 0, 0, ErrExchangeDisabled
	}
	cost := s.buyCostCents(credits)
	err = s.db.Transaction(func(tx *gorm.DB) error {
		ba, e := s.wallet.DeductTx(tx, wallet.TxnInput{
			TenantID:   tenantID,
			Cents:      cost,
			BizType:    wallet.BizBuyCredit,
			RefType:    "credit_purchase",
			OperatorID: operatorID,
			Memo:       fmt.Sprintf("购买 %d 算力值", credits),
		})
		if e != nil {
			return e
		}
		balanceAfter = ba
		ca, e := s.AddTx(tx, TxnInput{
			TenantID:   tenantID,
			Credits:    credits,
			BizType:    BizBuy,
			RefType:    "credit_purchase",
			OperatorID: operatorID,
			Memo:       fmt.Sprintf("充值 %d 算力值(消耗 %d 分)", credits, cost),
		})
		if e != nil {
			return e
		}
		creditsAfter = ca
		return nil
	})
	return creditsAfter, balanceAfter, err
}

// BuyCreditsBySpend 用指定金额(分)的余额按兑换比例购买算力值。
// 原子:同一事务内「扣余额 spendCents + 加算力值 + 双方流水」,任一失败整体回滚。
// 返回购买后的算力值余量、余额、本次实际到账算力值。
// spendCents 太小不足以兑换 1 算力值时返回 ErrInvalidAmount;余额不足返回 wallet.ErrInsufficientBalance。
func (s *Service) BuyCreditsBySpend(tenantID, spendCents, operatorID int64) (creditsAfter, balanceAfter, added int64, err error) {
	if s.nodeMode {
		return 0, 0, 0, ErrBuyDisabledOnNode
	}
	if spendCents <= 0 {
		return 0, 0, 0, ErrInvalidAmount
	}
	// 「余额兑换算力」开关门禁(中心形态;node 形态由 pricing.BuyCreditsNode 各自门禁)。
	if ok, e := s.exchangeEnabled(tenantID); e != nil {
		return 0, 0, 0, e
	} else if !ok {
		return 0, 0, 0, ErrExchangeDisabled
	}
	added = s.CentsToCredits(spendCents)
	if added <= 0 {
		return 0, 0, 0, ErrInvalidAmount
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		ba, e := s.wallet.DeductTx(tx, wallet.TxnInput{
			TenantID:   tenantID,
			Cents:      spendCents,
			BizType:    wallet.BizBuyCredit,
			RefType:    "credit_purchase",
			OperatorID: operatorID,
			Memo:       fmt.Sprintf("兑换 %d 算力值", added),
		})
		if e != nil {
			return e
		}
		balanceAfter = ba
		ca, e := s.AddTx(tx, TxnInput{
			TenantID:   tenantID,
			Credits:    added,
			BizType:    BizBuy,
			RefType:    "credit_purchase",
			OperatorID: operatorID,
			Memo:       fmt.Sprintf("充值兑换 %d 算力值(消耗 %.2f 元)", added, float64(spendCents)/100),
		})
		if e != nil {
			return e
		}
		creditsAfter = ca
		return nil
	})
	return creditsAfter, balanceAfter, added, err
}

// GrantSignupGift 给新企业按当前配置赠送算力值(平台赠送,无扣减方);额度 <=0 时不操作。
// 返回实际赠送量。失败由调用方决定是否阻断(赠送为非关键路径,通常best-effort)。
func (s *Service) GrantSignupGift(tenantID, operatorID int64) (int64, error) {
	if tenantID <= 0 {
		return 0, nil
	}
	g := s.NewOrgGiftCredits()
	if g <= 0 {
		return 0, nil
	}
	// 幂等:同一企业已赠送过则不再重复入账,防未来建号重试/补偿任务重复叠加。
	var existing int64
	if err := s.db.Model(&Transaction{}).
		Where("tenant_id = ? AND biz_type = ?", tenantID, BizSignupGift).
		Count(&existing).Error; err != nil {
		return 0, err
	}
	if existing > 0 {
		return 0, nil
	}
	if _, err := s.Add(TxnInput{
		TenantID:   tenantID,
		Credits:    g,
		BizType:    BizSignupGift,
		RefType:    "signup_gift",
		OperatorID: operatorID,
		Memo:       fmt.Sprintf("新企业注册赠送 %d 算力值", g),
	}); err != nil {
		return 0, err
	}
	return g, nil
}

// GrantSignupGiftFromAgent 代理自费给新客户赠送算力值:从【代理】扣减、入【客户】账户(1:1)。
// 用于中心代理(agent-web)新建客户时,代理开启了「新客自费赠送」的场景;仅在中心调用(代理控制台中心专属)。
//
// 与平台 GrantSignupGift 互斥且共用同一去重键:客户侧同样写 biz_type='signup_gift',故"一个客户至多一份
// 迎新礼"——无论先走平台还是代理路径,后到的都会被去重跳过。同事务原子:
//  1. 幂等检查:客户已有 signup_gift 流水 → 跳过(不扣代理),防建号重试/补偿重复扣代理;
//  2. 从代理扣(DeductTx 防超扣:代理算力不足返 ErrInsufficientCredits → 整笔回滚,不送也不污染客户);
//  3. 入客户账(biz_type=signup_gift,与平台赠送同口径)。
//
// credits<=0 视为不赠送。返回实际赠送量。失败由调用方决定是否阻断(赠送非关键路径,通常 best-effort)。
func (s *Service) GrantSignupGiftFromAgent(agentTenantID, customerTenantID, credits, operatorID int64) (int64, error) {
	if agentTenantID <= 0 || customerTenantID <= 0 || credits <= 0 {
		return 0, nil
	}
	if agentTenantID == customerTenantID {
		return 0, nil // 防御:自赠无意义(净零但产生误导流水);中心客户必为独立 org,正常不触发
	}
	var granted int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing int64
		if e := tx.Model(&Transaction{}).
			Where("tenant_id = ? AND biz_type = ?", customerTenantID, BizSignupGift).
			Count(&existing).Error; e != nil {
			return e
		}
		if existing > 0 {
			return nil // 已有迎新礼:幂等跳过,绝不重复扣代理
		}
		if _, e := s.DeductTx(tx, TxnInput{
			TenantID:   agentTenantID,
			Credits:    credits,
			BizType:    BizGrantOut,
			RefType:    "signup_gift",
			RefID:      customerTenantID,
			OperatorID: operatorID,
			Memo:       fmt.Sprintf("新客赠送 %d 算力值(给客户 #%d)", credits, customerTenantID),
		}); e != nil {
			return e // 代理算力不足/失败 → 整笔回滚
		}
		if _, e := s.AddTx(tx, TxnInput{
			TenantID:   customerTenantID,
			Credits:    credits,
			BizType:    BizSignupGift,
			RefType:    "signup_gift",
			RefID:      agentTenantID,
			OperatorID: operatorID,
			Memo:       fmt.Sprintf("代理赠送 %d 算力值", credits),
		}); e != nil {
			return e
		}
		granted = credits
		return nil
	})
	return granted, err
}

// List 算力值流水分页(按 id 倒序)。
func (s *Service) List(tenantID int64, page, pageSize int) ([]Transaction, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	q := s.db.Model(&Transaction{}).Where("tenant_id = ?", tenantID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Transaction
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (s *Service) readCreditsTx(tx *gorm.DB, tenantID int64) (int64, error) {
	var b Balance
	if err := tx.Where("tenant_id = ?", tenantID).First(&b).Error; err != nil {
		return 0, err
	}
	return b.Credits, nil
}

func (s *Service) writeTxn(tx *gorm.DB, in TxnInput, delta, after int64) error {
	return tx.Create(&Transaction{
		TenantID:     in.TenantID,
		Delta:        delta,
		CreditsAfter: after,
		BizType:      in.BizType,
		RefType:      in.RefType,
		RefID:        in.RefID,
		Memo:         in.Memo,
		OperatorID:   in.OperatorID,
	}).Error
}
