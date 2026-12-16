package service

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"xxgkami/backend/internal/model"
)

// Wallet transaction types. AmountCents is signed in the ledger: credits are
// positive and debits are negative.
const (
	WalletTxPayment     = "payment"
	WalletTxRefund      = "refund"
	WalletTxAdminAdjust = "admin_adjust"
	WalletTxRecharge    = "recharge"
)

// WalletService owns balance snapshots and the immutable wallet ledger.
type WalletService struct{ Core *Core }

func NewWalletService(core *Core) *WalletService { return &WalletService{Core: core} }

// YuanToCents converts a yuan amount to integer cents, rounding to the nearest
// cent. All balance arithmetic happens in cents; conversion is only allowed at
// API and legacy decimal boundaries.
func YuanToCents(v float64) int64 {
	return int64(math.Round(v * 100))
}

// CentsToYuan converts integer cents back to yuan for display payloads.
func CentsToYuan(c int64) float64 { return float64(c) / 100 }

// FormatCents renders integer cents as a two-decimal yuan string.
func FormatCents(c int64) string { return fmt.Sprintf("%.2f", float64(c)/100) }

// EnsureWalletTx returns the user's wallet row, creating it lazily inside the
// caller's transaction. The unique index on user_id plus ON CONFLICT DO NOTHING
// makes concurrent first-use safe on both SQLite and MySQL.
func EnsureWalletTx(tx *gorm.DB, userID uint) (*model.UserWallet, error) {
	var user model.User
	if err := tx.Select("id", "tenant_id").First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NewAppError(404, "用户不存在")
		}
		return nil, err
	}
	tenantID := user.TenantID
	if tenantID == 0 {
		tenantID = 1
	}
	now := time.Now()
	seed := model.UserWallet{
		UserID: userID, TenantID: tenantID, BalanceCents: 0, Version: 0,
		CreateTime: &now, UpdateTime: &now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
		return nil, err
	}
	var wallet model.UserWallet
	if err := tx.Where("user_id = ?", userID).First(&wallet).Error; err != nil {
		return nil, err
	}
	return &wallet, nil
}

// GetWallet returns the current wallet, creating a zero-balance row for
// existing users on first access.
func (s *WalletService) GetWallet(userID uint) (*model.UserWallet, error) {
	var wallet model.UserWallet
	err := withSQLiteRetry(func() error {
		return s.Core.DB.Transaction(func(tx *gorm.DB) error {
			var err error
			walletPtr, err := EnsureWalletTx(tx, userID)
			if err != nil {
				return err
			}
			wallet = *walletPtr
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return &wallet, nil
}

// ListTransactions returns a user's ledger page, newest first.
func (s *WalletService) ListTransactions(userID uint, page, size int, txType string) ([]model.WalletTransaction, int64, error) {
	page, size = normalizeWalletPage(page, size)
	q := s.Core.DB.Model(&model.WalletTransaction{}).Where("user_id = ?", userID)
	if txType = strings.TrimSpace(txType); txType != "" {
		q = q.Where("type = ?", txType)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.WalletTransaction
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// AdminListTransactions returns a cross-user ledger page for administrators.
func (s *WalletService) AdminListTransactions(userID uint, txType string, startTime, endTime *time.Time, page, size int) ([]model.WalletTransaction, int64, error) {
	page, size = normalizeWalletPage(page, size)
	q := s.Core.DB.Model(&model.WalletTransaction{})
	if userID > 0 {
		q = q.Where("user_id = ?", userID)
	}
	if txType = strings.TrimSpace(txType); txType != "" {
		q = q.Where("type = ?", txType)
	}
	if startTime != nil {
		q = q.Where("create_time >= ?", *startTime)
	}
	if endTime != nil {
		q = q.Where("create_time <= ?", *endTime)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.WalletTransaction
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func normalizeWalletPage(page, size int) (int, int) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	return page, size
}

// AdjustWalletParams describes a super-admin credit or debit operation.
type AdjustWalletParams struct {
	TargetUserID uint
	AmountCents  int64
	Direction    string // credit | debit
	Reason       string
	RequestID    string
	OperatorID   uint
	OperatorName string
	IPAddress    string
}

// AdjustBalance applies an administrator credit/debit to a user wallet and
// writes both the immutable wallet ledger row and an operation log in the same
// transaction. A repeated requestId is idempotent and returns the original
// transaction without moving money again.
func (s *WalletService) AdjustBalance(p AdjustWalletParams) (*model.UserWallet, *model.WalletTransaction, error) {
	p.Direction = strings.ToLower(strings.TrimSpace(p.Direction))
	p.Reason = strings.TrimSpace(p.Reason)
	p.RequestID = strings.TrimSpace(p.RequestID)
	if p.AmountCents <= 0 {
		return nil, nil, NewAppError(400, "调整金额必须大于 0")
	}
	if p.Direction != "credit" && p.Direction != "debit" {
		return nil, nil, NewAppError(400, "调整方向不正确")
	}
	if p.Reason == "" {
		return nil, nil, NewAppError(400, "请填写调整原因")
	}
	if p.RequestID == "" {
		return nil, nil, NewAppError(400, "缺少请求标识")
	}
	limit := int64(0)
	if raw := (&SettingsService{Core: s.Core}).Get("balance_admin_adjust_limit_cents", ""); raw != "" {
		if v, err := parseInt64(raw); err == nil {
			limit = v
		}
	}
	if limit > 0 && p.AmountCents > limit {
		return nil, nil, NewAppError(400, "超出单笔限额")
	}
	maxBalance := int64(0)
	if raw := (&SettingsService{Core: s.Core}).Get("balance_max_cents", ""); raw != "" {
		if v, err := parseInt64(raw); err == nil {
			maxBalance = v
		}
	}
	idempotencyKey := "admin_adjust:" + p.RequestID
	var existing model.WalletTransaction
	if err := s.Core.DB.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error; err == nil {
		if existing.UserID != p.TargetUserID {
			return nil, nil, NewAppError(409, "请求标识已被使用")
		}
		expectedAmount := p.AmountCents
		if p.Direction == "debit" {
			expectedAmount = -p.AmountCents
		}
		if existing.Type != WalletTxAdminAdjust || existing.AmountCents != expectedAmount {
			return nil, nil, NewAppError(409, "该请求标识已用于不同的调整内容")
		}
		wallet, wErr := s.GetWallet(existing.UserID)
		if wErr != nil {
			return nil, nil, wErr
		}
		return wallet, &existing, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}

	var wallet model.UserWallet
	var ledger model.WalletTransaction
	err := withSQLiteRetry(func() error {
		return s.Core.DB.Transaction(func(tx *gorm.DB) error {
			var user model.User
			if err := tx.First(&user, p.TargetUserID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return NewAppError(404, "用户不存在")
				}
				return err
			}
			walletPtr, err := EnsureWalletTx(tx, p.TargetUserID)
			if err != nil {
				return err
			}
			wallet = *walletPtr
			now := time.Now()
			if p.Direction == "credit" {
				q := tx.Model(&model.UserWallet{}).Where("user_id = ?", p.TargetUserID)
				if maxBalance > 0 {
					q = q.Where("balance_cents + ? <= ?", p.AmountCents, maxBalance)
				}
				res := q.Updates(map[string]any{
					"balance_cents": gorm.Expr("balance_cents + ?", p.AmountCents),
					"version":       gorm.Expr("version + 1"),
					"update_time":   now,
				})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					if maxBalance > 0 {
						return NewAppError(400, "超出用户余额上限")
					}
					return NewAppError(409, "钱包更新失败，请重试")
				}
			} else {
				res := tx.Model(&model.UserWallet{}).
					Where("user_id = ? AND balance_cents >= ?", p.TargetUserID, p.AmountCents).
					Updates(map[string]any{
						"balance_cents": gorm.Expr("balance_cents - ?", p.AmountCents),
						"version":       gorm.Expr("version + 1"),
						"update_time":   now,
					})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					return NewAppError(400, "余额不足")
				}
			}
			if err := tx.Where("user_id = ?", p.TargetUserID).First(&wallet).Error; err != nil {
				return err
			}
			signed := p.AmountCents
			if p.Direction == "debit" {
				signed = -p.AmountCents
			}
			ledger = model.WalletTransaction{
				UserID: p.TargetUserID, Type: WalletTxAdminAdjust, AmountCents: signed,
				BalanceAfterCents: wallet.BalanceCents, BizType: "manual", BizNo: p.RequestID,
				IdempotencyKey: idempotencyKey, Remark: p.Reason,
				OperatorType: "admin", OperatorID: p.OperatorID, OperatorName: p.OperatorName,
				CreateTime: now,
			}
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
			content := fmt.Sprintf("wallet.adjust targetUser=%d direction=%s amountCents=%d balanceBefore=%d balanceAfter=%d reason=%s requestId=%s",
				p.TargetUserID, p.Direction, p.AmountCents, wallet.BalanceCents-signed, wallet.BalanceCents, p.Reason, p.RequestID)
			op := model.OperationLog{
				AdminID: p.OperatorID, AdminUsername: p.OperatorName, OperationType: "wallet.adjust",
				OperationContent: content, IPAddress: p.IPAddress, CreateTime: now,
			}
			return tx.Create(&op).Error
		})
	})
	if err != nil {
		if isDuplicateKeyError(err) {
			if fetchErr := s.Core.DB.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error; fetchErr == nil {
				if existing.UserID != p.TargetUserID {
					return nil, nil, NewAppError(409, "请求标识已被使用")
				}
				walletPtr, wErr := s.GetWallet(existing.UserID)
				if wErr != nil {
					return nil, nil, wErr
				}
				return walletPtr, &existing, nil
			}
		}
		return nil, nil, err
	}
	return &wallet, &ledger, nil
}

// RefundOrderParams describes a super-admin refund of a completed balance order.
type RefundOrderParams struct {
	OrderNo      string
	Reason       string
	RequestID    string
	DisableCards bool
	OperatorID   uint
	OperatorName string
	IPAddress    string
}

// RefundBalanceOrder refunds a completed balance-paid order exactly once. It
// refuses orders whose cards have already been used, credits the wallet and
// marks the order refunded atomically. The original payment ledger row is never
// modified.
func (s *WalletService) RefundBalanceOrder(p RefundOrderParams) (*model.Order, *model.UserWallet, *model.WalletTransaction, error) {
	p.Reason = strings.TrimSpace(p.Reason)
	p.RequestID = strings.TrimSpace(p.RequestID)
	if p.Reason == "" {
		return nil, nil, nil, NewAppError(400, "请填写退款原因")
	}
	if p.RequestID == "" {
		return nil, nil, nil, NewAppError(400, "缺少请求标识")
	}
	idempotencyKey := "refund:" + p.OrderNo
	var existing model.WalletTransaction
	if err := s.Core.DB.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error; err == nil {
		var order model.Order
		if err := s.Core.DB.Where("order_no = ?", p.OrderNo).First(&order).Error; err != nil {
			return nil, nil, nil, err
		}
		wallet, wErr := s.GetWallet(existing.UserID)
		if wErr != nil {
			return nil, nil, nil, wErr
		}
		return &order, wallet, &existing, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil, err
	}

	var order model.Order
	var wallet model.UserWallet
	var ledger model.WalletTransaction
	err := withSQLiteRetry(func() error {
		return s.Core.DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("order_no = ?", p.OrderNo).First(&order).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return NewAppError(404, "订单不存在")
				}
				return err
			}
			if order.PaymentMethod != "balance" {
				return NewAppError(400, "仅支持余额支付订单退款")
			}
			if order.Status == "refunded" {
				return NewAppError(409, "退款已处理，请勿重复提交")
			}
			if order.Status != "completed" {
				return NewAppError(409, "订单状态不允许退款")
			}
			var payCount int64
			if err := tx.Model(&model.WalletTransaction{}).Where("idempotency_key = ?", "pay:"+order.OrderNo).Count(&payCount).Error; err != nil {
				return err
			}
			if payCount == 0 {
				return NewAppError(409, "仅支持余额支付订单退款")
			}
			var usedCards int64
			if err := tx.Model(&model.Card{}).Where("order_no = ? AND status <> 0", order.OrderNo).Count(&usedCards).Error; err != nil {
				return err
			}
			if usedCards > 0 {
				return NewAppError(400, "卡密已被使用或停用，无法退款")
			}
			amountCents := YuanToCents(order.TotalPrice)
			if amountCents <= 0 {
				return NewAppError(400, "订单金额无效")
			}
			walletPtr, err := EnsureWalletTx(tx, order.UserID)
			if err != nil {
				return err
			}
			wallet = *walletPtr
			now := time.Now()
			res := tx.Model(&model.UserWallet{}).Where("user_id = ?", order.UserID).
				Updates(map[string]any{
					"balance_cents": gorm.Expr("balance_cents + ?", amountCents),
					"version":       gorm.Expr("version + 1"),
					"update_time":   now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(409, "钱包更新失败，请重试")
			}
			if err := tx.Where("user_id = ?", order.UserID).First(&wallet).Error; err != nil {
				return err
			}
			ledger = model.WalletTransaction{
				UserID: order.UserID, Type: WalletTxRefund, AmountCents: amountCents,
				BalanceAfterCents: wallet.BalanceCents, BizType: "order", BizNo: order.OrderNo,
				IdempotencyKey: idempotencyKey, Remark: p.Reason,
				OperatorType: "admin", OperatorID: p.OperatorID, OperatorName: p.OperatorName,
				CreateTime: now,
			}
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
			// A refund must always invalidate unused cards from the order;
			// otherwise the buyer could keep the cards after getting the money back.
			var orderCards []model.Card
			if err := tx.Where("order_no = ? AND status = 0", order.OrderNo).Find(&orderCards).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.Card{}).Where("order_no = ? AND status = 0", order.OrderNo).
				Update("status", 2).Error; err != nil {
				return err
			}
			for _, card := range orderCards {
				if card.EncryptionType == "advanced" {
					if err := tx.Model(&model.CardStatus{}).Where("card_hash = ?", card.EncryptedKey).Update("is_valid", 0).Error; err != nil {
						return err
					}
				}
			}
			res = tx.Model(&model.Order{}).Where("order_no = ? AND status = ?", order.OrderNo, "completed").
				Updates(map[string]any{"status": "refunded", "update_time": now})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(409, "订单状态已变化，无法退款")
			}
			order.Status = "refunded"
			order.UpdateTime = &now
			content := fmt.Sprintf("wallet.refund orderNo=%s amountCents=%d disableCards=true reason=%s requestId=%s",
				order.OrderNo, amountCents, p.Reason, p.RequestID)
			op := model.OperationLog{
				AdminID: p.OperatorID, AdminUsername: p.OperatorName, OperationType: "wallet.refund",
				OperationContent: content, IPAddress: p.IPAddress, CreateTime: now,
			}
			return tx.Create(&op).Error
		})
	})
	if err != nil {
		if isDuplicateKeyError(err) {
			if fetchErr := s.Core.DB.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error; fetchErr == nil {
				if oErr := s.Core.DB.Where("order_no = ?", p.OrderNo).First(&order).Error; oErr == nil {
					walletPtr, wErr := s.GetWallet(existing.UserID)
					if wErr != nil {
						return nil, nil, nil, wErr
					}
					return &order, walletPtr, &existing, nil
				}
			}
		}
		return nil, nil, nil, err
	}
	return &order, &wallet, &ledger, nil
}

func parseInt64(raw string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
}
