package service

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"xxgkami/backend/internal/model"
)

// Recharge statuses.
const (
	RechargeStatusPending   = "pending"
	RechargeStatusCompleted = "completed"
	RechargeStatusFailed    = "failed"
	RechargeStatusCancelled = "cancelled"
)

const (
	rechargeMinCents = int64(100)      // 1.00 CNY
	rechargeMaxCents = int64(10000000) // 100,000.00 CNY
)

// RechargeService handles user-initiated Epay top-ups. It shares the Epay
// credentials with order payments but uses a fully separate recharge order
// table and callback path.
type RechargeService struct{ Core *Core }

func NewRechargeService(core *Core) *RechargeService { return &RechargeService{Core: core} }

func (s *RechargeService) RechargeEnabled() bool {
	settings := &SettingsService{Core: s.Core}
	return settings.Bool("balance_enabled", false) && settings.Bool("balance_recharge_enabled", false)
}

// CreateRechargePaymentURL validates the amount, creates a pending recharge
// order and builds the Epay submit URL. Recharge orders are intentionally not
// reusable: each request gets a fresh recharge_no.
func (s *RechargeService) CreateRechargePaymentURL(userID uint, amountCents int64, paymentMethod string) (*model.RechargeOrder, string, error) {
	if !s.RechargeEnabled() {
		return nil, "", NewAppError(400, "余额充值未开启")
	}
	if amountCents < rechargeMinCents {
		return nil, "", NewAppError(400, "充值金额不能低于 1 元")
	}
	if amountCents > rechargeMaxCents {
		return nil, "", NewAppError(400, "充值金额超出单笔上限")
	}
	paymentMethod = strings.ToLower(strings.TrimSpace(paymentMethod))
	if paymentMethod == "" {
		paymentMethod = "alipay"
	}
	if paymentMethod != "alipay" && paymentMethod != "wxpay" && paymentMethod != "qqpay" {
		return nil, "", NewAppError(400, "不支持的支付方式")
	}
	var user model.User
	if err := s.Core.DB.Select("id", "username", "status").First(&user, userID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, "", NewAppError(404, "用户不存在")
		}
		return nil, "", err
	}
	if user.Status != 1 {
		return nil, "", NewAppError(403, "用户已被禁用")
	}

	settings := &SettingsService{Core: s.Core}
	maxBalance, _ := strconv.ParseInt(settings.Get("balance_max_cents", "0"), 10, 64)
	if maxBalance > 0 {
		wallet, err := (&WalletService{Core: s.Core}).GetWallet(userID)
		if err != nil {
			return nil, "", err
		}
		if wallet.BalanceCents+amountCents > maxBalance {
			return nil, "", NewAppError(400, "充值后将超出账户余额上限")
		}
	}
	apiURL := strings.TrimRight(settings.Get("epay_api_url", ""), "/")
	pid := settings.Get("epay_pid", "")
	key := settings.Get("epay_key", "")
	if apiURL == "" || pid == "" || key == "" {
		return nil, "", NewAppError(400, "支付系统未配置")
	}
	rechargeNo, err := newRechargeNo(time.Now())
	if err != nil {
		return nil, "", err
	}
	now := time.Now()
	order := &model.RechargeOrder{
		RechargeNo: rechargeNo, UserID: userID, AmountCents: amountCents,
		Status: RechargeStatusPending, PaymentMethod: paymentMethod,
		CreateTime: now, UpdateTime: &now,
	}
	if err := s.Core.DB.Create(order).Error; err != nil {
		return nil, "", err
	}

	siteURL := strings.TrimRight(settings.Get("site_url", s.Core.Cfg.SiteURL), "/")
	notifyURL := settings.Get("epay_recharge_notify_url", "")
	if notifyURL == "" {
		notifyURL = siteURL + "/api/payment/recharge/notify"
	}
	returnURL := siteURL + "/api/payment/recharge/return"
	params := map[string]string{
		"pid": pid, "type": paymentMethod, "out_trade_no": rechargeNo,
		"notify_url": notifyURL, "return_url": returnURL, "name": "余额充值",
		"money": fmt.Sprintf("%.2f", float64(amountCents)/100), "clientip": "127.0.0.1",
		"device": "pc", "sign_type": "MD5",
	}
	params["sign"] = generateEpaySign(params, key)
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	return order, apiURL + "/submit.php?" + q.Encode(), nil
}

func newRechargeNo(now time.Time) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成充值单号失败: %w", err)
	}
	return fmt.Sprintf("RC%d%s", now.UnixMilli(), hex.EncodeToString(buf)), nil
}

// ListRechargeOrders returns the current user's recharge history, newest first.
func (s *RechargeService) ListRechargeOrders(userID uint, page, size int) ([]model.RechargeOrder, int64, error) {
	page, size = normalizeWalletPage(page, size)
	q := s.Core.DB.Model(&model.RechargeOrder{}).Where("user_id = ?", userID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.RechargeOrder
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// HandleRechargeNotify verifies and applies an Epay recharge callback. The
// callback is idempotent by recharge_no and by the unique gateway trade_no.
func (s *RechargeService) HandleRechargeNotify(params map[string]string) error {
	if !NewPaymentService(s.Core).VerifyNotify(params) {
		return NewAppError(400, "签名验证失败")
	}
	if params["trade_status"] != "TRADE_SUCCESS" {
		return NewAppError(400, "支付未成功")
	}
	rechargeNo := strings.TrimSpace(params["out_trade_no"])
	tradeNo := strings.TrimSpace(params["trade_no"])
	if rechargeNo == "" {
		return NewAppError(400, "缺少充值单号")
	}
	if tradeNo == "" {
		return NewAppError(400, "缺少支付单号")
	}
	settings := &SettingsService{Core: s.Core}
	if pid := params["pid"]; pid != "" && pid != settings.Get("epay_pid", "") {
		return NewAppError(400, "商户号不匹配")
	}
	var order model.RechargeOrder
	if err := s.Core.DB.Where("recharge_no = ?", rechargeNo).First(&order).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return NewAppError(404, "充值单不存在")
		}
		return err
	}
	if params["money"] == "" {
		return NewAppError(400, "缺少支付金额")
	}
	amount, err := strconv.ParseFloat(params["money"], 64)
	if err != nil || math.Abs(amount-float64(order.AmountCents)/100) > 0.009 {
		return NewAppError(400, "支付金额与充值单不一致")
	}
	_, err = s.completeRechargeWithTradeNo(rechargeNo, tradeNo)
	return err
}

// completeRechargeWithTradeNo claims a pending recharge, credits the wallet,
// writes the ledger row and marks the recharge completed in one transaction.
func (s *RechargeService) completeRechargeWithTradeNo(rechargeNo, tradeNo string) (bool, error) {
	var order model.RechargeOrder
	var wallet model.UserWallet
	var ledger model.WalletTransaction
	var fulfilled bool
	err := withSQLiteRetry(func() error {
		return s.Core.DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("recharge_no = ?", rechargeNo).First(&order).Error; err != nil {
				if err == gorm.ErrRecordNotFound {
					return NewAppError(404, "充值单不存在")
				}
				return err
			}
			if order.Status == RechargeStatusCompleted {
				fulfilled = false
				return nil
			}
			if order.Status != RechargeStatusPending {
				return NewAppError(409, "充值单状态不允许完成")
			}
			var user model.User
			if err := tx.Select("id", "username", "status").First(&user, order.UserID).Error; err != nil {
				return err
			}
			if user.Status != 1 {
				return NewAppError(403, "用户已被禁用")
			}
			now := time.Now()
			res := tx.Model(&model.RechargeOrder{}).
				Where("recharge_no = ? AND status = ?", rechargeNo, RechargeStatusPending).
				Updates(map[string]any{"status": "processing", "trade_no": tradeNo, "update_time": now})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(409, "充值单已被其他请求处理")
			}
			walletPtr, err := EnsureWalletTx(tx, order.UserID)
			if err != nil {
				return err
			}
			wallet = *walletPtr
			maxBalance := int64(0)
			if raw := (&SettingsService{Core: s.Core}).Get("balance_max_cents", ""); raw != "" {
				if v, parseErr := parseInt64(raw); parseErr == nil {
					maxBalance = v
				}
			}
			q := tx.Model(&model.UserWallet{}).Where("user_id = ?", order.UserID)
			if maxBalance > 0 {
				q = q.Where("balance_cents + ? <= ?", order.AmountCents, maxBalance)
			}
			res = q.Updates(map[string]any{
				"balance_cents": gorm.Expr("balance_cents + ?", order.AmountCents),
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
			if err := tx.Where("user_id = ?", order.UserID).First(&wallet).Error; err != nil {
				return err
			}
			ledger = model.WalletTransaction{
				UserID: order.UserID, Type: WalletTxRecharge, AmountCents: order.AmountCents,
				BalanceAfterCents: wallet.BalanceCents, BizType: "recharge", BizNo: order.RechargeNo,
				IdempotencyKey: "recharge:" + order.RechargeNo, TradeNo: model.NullableString(tradeNo), Remark: "余额充值",
				OperatorType: "user", OperatorID: order.UserID, OperatorName: user.Username, CreateTime: now,
			}
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
			res = tx.Model(&model.RechargeOrder{}).
				Where("recharge_no = ? AND status = ?", rechargeNo, "processing").
				Updates(map[string]any{"status": RechargeStatusCompleted, "paid_time": now, "update_time": now})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(409, "充值单完成状态更新失败，请重试")
			}
			order.Status = RechargeStatusCompleted
			order.TradeNo = &tradeNo
			order.PaidTime = &now
			order.UpdateTime = &now
			fulfilled = true
			return nil
		})
	})
	if err != nil {
		// A duplicate trade_no or a concurrent callback may have committed. If
		// this recharge is already completed, treat it as an idempotent replay.
		var current model.RechargeOrder
		if s.Core.DB.Where("recharge_no = ?", rechargeNo).First(&current).Error == nil && current.Status == RechargeStatusCompleted {
			return false, nil
		}
		return false, err
	}
	return fulfilled, nil
}

// RechargeOrderResponse is the API shape used by the user recharge list.
func RechargeOrderResponse(o model.RechargeOrder) map[string]any {
	resp := map[string]any{
		"rechargeNo": o.RechargeNo, "userId": o.UserID, "amountCents": o.AmountCents,
		"amount": FormatCents(o.AmountCents), "status": o.Status, "paymentMethod": o.PaymentMethod,
		"createTime": o.CreateTime, "paidTime": o.PaidTime,
	}
	if o.TradeNo != nil {
		resp["tradeNo"] = *o.TradeNo
	}
	return resp
}
