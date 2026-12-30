package wallet

import (
	"errors"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrInvalidAmount 金额必须为正。
	ErrInvalidAmount = errors.New("wallet: amount must be positive")
	// ErrInsufficientBalance 余额不足(扣减时 balance < amount,或账户不存在)。
	ErrInsufficientBalance = errors.New("wallet: insufficient balance")
)

// Service 余额钱包服务。
//
// 并发安全:扣减用「UPDATE ... WHERE balance_cents>=amount」(InnoDB 行锁)+
// RowsAffected 校验,从根上杜绝并发超扣;version 仅作审计计数。
// 入账用 upsert(ON DUPLICATE KEY UPDATE)保证首次入账自动建行、且并发安全。
//
// 所有变更都同事务内写一条 wallet_transactions,记录 balance_after 便于对账。
type Service struct {
	db  *gorm.DB
	log *zap.Logger
}

// NewService 构造。
func NewService(db *gorm.DB, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{db: db, log: log}
}

// TxnInput 一次余额变动的输入。Cents 始终为正,方向由调用的方法(Deposit/Deduct)决定。
type TxnInput struct {
	TenantID   int64
	Cents      int64
	BizType    string
	RefType    string
	RefID      int64
	OperatorID int64
	Memo       string
}

// Get 返回租户余额(分);无账户视为 0。
func (s *Service) Get(tenantID int64) (int64, error) {
	var b Balance
	err := s.db.Where("tenant_id = ?", tenantID).First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return b.BalanceCents, nil
}

// CustomerRechargeByAgent 汇总某代理名下所有 C端企业(organizations.parent_agent_id=agentTenantID,
// org_type='enterprise')的累计「充值」额(分)。仅统 biz_type='recharge'(企业主动扫码充值入账),
// 不含代理代充(agent_grant_*)、余额兑换、超管调账等。供代理钱包「C端累计充值」醒目卡片(R4)。
func (s *Service) CustomerRechargeByAgent(agentTenantID int64) (int64, error) {
	if agentTenantID <= 0 {
		return 0, nil
	}
	var total int64
	err := s.db.Model(&Transaction{}).
		Joins("JOIN organizations o ON o.id = wallet_transactions.tenant_id").
		Where("o.parent_agent_id = ? AND o.org_type = ? AND wallet_transactions.biz_type = ?",
			agentTenantID, "enterprise", BizRecharge).
		Select("COALESCE(SUM(wallet_transactions.delta_cents),0)").
		Scan(&total).Error
	return total, err
}

// RechargeInfo 一条租户的「最近一次自助充值」信息(R4 企业列表展示用)。
type RechargeInfo struct {
	Cents int64     // 最近一次充值金额(分)
	At    time.Time // 最近一次充值时间
}

// LastRechargeByTenants 批量取多个租户「最近一次自助充值」(biz_type='recharge' 按 created_at 最新一条)。
// 缺充值记录的 id 不出现在 map 中。供企业列表展示"余额 + 最近自助充值"(R4)。
func (s *Service) LastRechargeByTenants(ids []int64) (map[int64]RechargeInfo, error) {
	out := map[int64]RechargeInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	// 每租户取 biz_type='recharge' 的最新一条(id 最大=最近)。用窗口无关的"按 tenant 分组取 max(id)"两步,
	// 避免 MySQL 版本不支持窗口函数:先取每租户最大 id,再回表取金额/时间。
	type idRow struct {
		TenantID int64
		MaxID    int64
	}
	var maxRows []idRow
	if err := s.db.Model(&Transaction{}).
		Select("tenant_id, MAX(id) AS max_id").
		Where("tenant_id IN ? AND biz_type = ?", ids, BizRecharge).
		Group("tenant_id").Scan(&maxRows).Error; err != nil {
		return nil, err
	}
	if len(maxRows) == 0 {
		return out, nil
	}
	txnIDs := make([]int64, 0, len(maxRows))
	for _, r := range maxRows {
		txnIDs = append(txnIDs, r.MaxID)
	}
	var txns []Transaction
	if err := s.db.Where("id IN ?", txnIDs).Find(&txns).Error; err != nil {
		return nil, err
	}
	for _, t := range txns {
		out[t.TenantID] = RechargeInfo{Cents: t.DeltaCents, At: t.CreatedAt}
	}
	return out, nil
}

// BalancesByTenants 批量取多个租户余额(分);缺账户的 id 不出现在 map 中(视为 0)。
func (s *Service) BalancesByTenants(ids []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []Balance
	if err := s.db.Where("tenant_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, b := range rows {
		out[b.TenantID] = b.BalanceCents
	}
	return out, nil
}

// DepositTx 在给定事务内入账(充值/退款/分账收益),返回变动后余额。
func (s *Service) DepositTx(tx *gorm.DB, in TxnInput) (int64, error) {
	if in.Cents <= 0 {
		return 0, ErrInvalidAmount
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"balance_cents": gorm.Expr("balance_cents + ?", in.Cents),
			"version":       gorm.Expr("version + 1"),
		}),
	}).Create(&Balance{TenantID: in.TenantID, BalanceCents: in.Cents}).Error; err != nil {
		return 0, err
	}
	after, err := s.readBalanceTx(tx, in.TenantID)
	if err != nil {
		return 0, err
	}
	if err := s.writeTxn(tx, in, in.Cents, after); err != nil {
		return 0, err
	}
	return after, nil
}

// DeductTx 在给定事务内扣减(防超扣),返回变动后余额。余额不足返回 ErrInsufficientBalance。
func (s *Service) DeductTx(tx *gorm.DB, in TxnInput) (int64, error) {
	if in.Cents <= 0 {
		return 0, ErrInvalidAmount
	}
	res := tx.Model(&Balance{}).
		Where("tenant_id = ? AND balance_cents >= ?", in.TenantID, in.Cents).
		Updates(map[string]any{
			"balance_cents": gorm.Expr("balance_cents - ?", in.Cents),
			"version":       gorm.Expr("version + 1"),
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrInsufficientBalance
	}
	after, err := s.readBalanceTx(tx, in.TenantID)
	if err != nil {
		return 0, err
	}
	if err := s.writeTxn(tx, in, -in.Cents, after); err != nil {
		return 0, err
	}
	return after, nil
}

// Deposit / Deduct:自带事务的便捷版,内部包一层 db.Transaction。
func (s *Service) Deposit(in TxnInput) (int64, error) {
	var after int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		a, e := s.DepositTx(tx, in)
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

// List 余额流水分页(按 id 倒序)。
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

func (s *Service) readBalanceTx(tx *gorm.DB, tenantID int64) (int64, error) {
	var b Balance
	if err := tx.Where("tenant_id = ?", tenantID).First(&b).Error; err != nil {
		return 0, err
	}
	return b.BalanceCents, nil
}

func (s *Service) writeTxn(tx *gorm.DB, in TxnInput, delta, after int64) error {
	return tx.Create(&Transaction{
		TenantID:     in.TenantID,
		DeltaCents:   delta,
		BalanceAfter: after,
		BizType:      in.BizType,
		RefType:      in.RefType,
		RefID:        in.RefID,
		Memo:         in.Memo,
		OperatorID:   in.OperatorID,
	}).Error
}
