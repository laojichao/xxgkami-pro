package service

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"xxgkami/backend/internal/model"
)

type OrderService struct{ Core *Core }

func NewOrderService(core *Core) *OrderService { return &OrderService{Core: core} }

func (s *OrderService) CreateOrder(req model.CreateOrderRequest) (*model.Order, error) {
	// Kept for internal/admin callers and older tests: it retains the historic
	// ability to issue cards without payment. Public HTTP requests go through
	// CreateOrderAs so untrusted callers cannot opt into this path.
	return s.CreateOrderAs(req, true)
}

// CreateOrderAs creates an order. Orders always issue advanced-encrypted
// cards, so quantity is capped at 5 for public callers and 100 for admins.
// Non-admin callers can never trigger the free-issue path when payment is disabled.
func (s *OrderService) CreateOrderAs(req model.CreateOrderRequest, isAdmin bool) (*model.Order, error) {
	if req.Quantity <= 0 {
		req.Quantity = 1
	}
	if !isAdmin && req.Quantity > 5 {
		return nil, NewAppError(400, "单笔订单数量不能超过 5")
	}
	if isAdmin && req.Quantity > 100 {
		return nil, NewAppError(400, "单笔订单数量不能超过 100")
	}
	if req.CardType == "" {
		req.CardType = "time"
	}
	req.PaymentMethod = strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	// Price always comes from the pricing table or the server-side fallback
	// table; a client-supplied unit price must never be trusted.
	unitPrice := 0.0
	duration, totalCount := 0, 0
	if req.PricingID > 0 {
		var pricing model.CardPricing
		if err := s.Core.DB.First(&pricing, req.PricingID).Error; err != nil {
			return nil, NewAppError(400, "卡密规格不存在")
		}
		unitPrice = pricing.Price
		req.CardType = pricing.Type
		if pricing.Type == "time" {
			duration = pricing.Value
		} else {
			totalCount = pricing.Value
		}
		if pricing.Description != "" {
			req.CardSpec = pricing.Description
		} else {
			req.CardSpec = ""
		}
	} else {
		if unitPrice <= 0 {
			unitPrice = fallbackPrice(req.CardType, req.CardSpec)
		}
		if req.CardType == "time" {
			duration = parseSpecValue(req.CardSpec)
		} else {
			totalCount = parseSpecValue(req.CardSpec)
		}
	}
	if unitPrice <= 0 {
		return nil, NewAppError(400, "无法确定卡密价格")
	}
	epayEnabled := NewPaymentService(s.Core).IsEnabled()
	balanceEnabled := NewPaymentService(s.Core).BalancePayEnabled()
	if req.PaymentMethod == "" {
		switch {
		case epayEnabled:
			req.PaymentMethod = "wechat"
		case balanceEnabled:
			req.PaymentMethod = "balance"
		default:
			req.PaymentMethod = "wechat"
		}
	}
	isBalance := req.PaymentMethod == "balance"
	if isBalance && req.UserID == 0 {
		return nil, NewAppError(401, "请先登录后再使用余额支付")
	}
	if isBalance && !balanceEnabled {
		return nil, NewAppError(400, "余额支付未开启")
	}
	if !epayEnabled && !balanceEnabled && !isAdmin {
		return nil, NewAppError(403, "支付功能未开启，暂不支持在线下单")
	}
	if !isBalance && !epayEnabled && !isAdmin {
		return nil, NewAppError(400, "在线支付未开启，请选择余额支付")
	}
	now := time.Now()
	order := model.Order{
		UserID: req.UserID, Username: req.Username, CardType: req.CardType, CardSpec: req.CardSpec,
		Duration: duration, TotalCount: totalCount,
		Quantity: req.Quantity, UnitPrice: unitPrice, TotalPrice: unitPrice * float64(req.Quantity),
		PaymentMethod: req.PaymentMethod, CreateTime: &now, UpdateTime: &now,
	}
	// Persist the order before issuing cards. If card generation fails the
	// order is marked failed instead of leaving orphaned cards behind.
	order.Status = "pending"
	if err := s.createOrderRow(&order, now); err != nil {
		return nil, err
	}
	if !epayEnabled && !balanceEnabled {
		cardReq := model.CreateCardsRequest{
			Count: req.Quantity, CardType: req.CardType, Duration: duration, TotalCount: totalCount,
			VerifyMethod: "web", EncryptionType: "advanced", AllowReverify: 1, OrderNo: order.OrderNo,
		}
		var cards []model.Card
		var cardKeys string
		err := s.Core.DB.Transaction(func(tx *gorm.DB) error {
			var err error
			cards, err = NewCardService(s.Core).CreateCardsInTx(tx, cardReq, "user", req.UserID, req.Username)
			if err != nil {
				return err
			}
			keys := make([]string, len(cards))
			for i, c := range cards {
				keys[i] = c.CardKey
			}
			cardKeys = strings.Join(keys, ",")
			res := tx.Model(&model.Order{}).
				Where("id = ? AND status = ?", order.ID, "pending").
				Updates(map[string]any{
					"status": "completed", "pay_time": now, "card_keys": cardKeys, "update_time": now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(409, "订单状态已变化，无法完成")
			}
			return nil
		})
		if err != nil {
			s.Core.DB.Model(&order).Where("id = ? AND status = ?", order.ID, "pending").Update("status", "failed")
			return nil, err
		}
		order.CardKeys = cardKeys
		order.Status = "completed"
		order.PayTime = &now
		NewCardService(s.Core).notifyCardsCreated(cards, cardReq, req.Username)
	}
	if req.Email != "" {
		go s.Core.Mail.SendOrderNotification(req.Email, order.OrderNo)
	}
	if order.Status == "completed" {
		s.Core.Hooks.Dispatch("order.completed", map[string]any{"orderNo": order.OrderNo, "userId": order.UserID, "amount": order.TotalPrice})
	}
	s.Core.Chain.Append(fmt.Sprintf("order.created no=%s user=%d amount=%.2f status=%s", order.OrderNo, order.UserID, order.TotalPrice, order.Status))
	return &order, nil
}

// newOrderNo returns a 32-character order number with 64 bits of crypto/rand
// entropy: ORD + Unix milliseconds + 16 hex characters. Collisions are
// practically impossible, but createOrderRow still retries on duplicate-key
// errors so concurrent creation stays safe.
func newOrderNo(now time.Time) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成订单号失败: %w", err)
	}
	return fmt.Sprintf("ORD%d%s", now.UnixMilli(), hex.EncodeToString(buf)), nil
}

func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate entry") || strings.Contains(msg, "unique constraint") || strings.Contains(msg, "unique failed")
}

func (s *OrderService) createOrderRow(order *model.Order, now time.Time) error {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		no, err := newOrderNo(now)
		if err != nil {
			return err
		}
		order.OrderNo = no
		order.ID = 0
		lastErr = s.Core.DB.Create(order).Error
		if lastErr == nil {
			return nil
		}
		if !isDuplicateKeyError(lastErr) {
			return lastErr
		}
	}
	return fmt.Errorf("分配唯一订单号失败: %w", lastErr)
}

func fallbackPrice(cardType, spec string) float64 {
	value := parseSpecValue(spec)
	if cardType == "time" {
		switch value {
		case 7:
			return 0.01
		case 15:
			return 0.02
		case 30:
			return 35
		case 60:
			return 65
		case 90:
			return 90
		case 180:
			return 168
		}
	} else {
		switch value {
		case 50:
			return 12
		case 100:
			return 22
		case 200:
			return 40
		case 500:
			return 95
		case 1000:
			return 180
		}
	}
	return 0
}

// orderCardSnapshot returns the card spec captured on the order. Orders
// created before the duration/total_count snapshot columns were introduced
// have zero values; parse their legacy card_spec text so they remain
// fulfilable after an upgrade.
func orderCardSnapshot(order *model.Order) (int, int) {
	duration, totalCount := order.Duration, order.TotalCount
	if duration <= 0 {
		duration = parseSpecValue(order.CardSpec)
	}
	if totalCount <= 0 {
		totalCount = parseSpecValue(order.CardSpec)
	}
	return duration, totalCount
}

func parseSpecValue(spec string) int {
	digits := ""
	for _, r := range spec {
		if r >= '0' && r <= '9' {
			digits += string(r)
		} else if digits != "" {
			break
		}
	}
	var n int
	fmt.Sscanf(digits, "%d", &n)
	return n
}

// PayOrderWithBalance atomically pays a pending balance order: it claims the
// order, debits the wallet with a conditional UPDATE (never below zero), writes
// the unique ledger row, issues cards and completes the order in one database
// transaction. Any failure rolls everything back, leaving the order pending.
func (s *OrderService) PayOrderWithBalance(userID uint, orderNo string) (*model.Order, *model.UserWallet, error) {
	orderNo = strings.TrimSpace(orderNo)
	if orderNo == "" {
		return nil, nil, NewAppError(400, "订单号不能为空")
	}
	// Fast idempotency check for a retried request whose first attempt already
	// committed but whose response was lost.
	var pre model.Order
	if err := s.Core.DB.Where("order_no = ?", orderNo).First(&pre).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil, NewAppError(404, "订单不存在")
		}
		return nil, nil, err
	}
	if pre.UserID != userID {
		return nil, nil, NewAppError(403, "无权操作此订单")
	}
	if pre.Status == "completed" {
		var paidCount int64
		if err := s.Core.DB.Model(&model.WalletTransaction{}).
			Where("idempotency_key = ?", "pay:"+orderNo).Count(&paidCount).Error; err != nil {
			return nil, nil, err
		}
		if paidCount > 0 {
			wallet, err := NewWalletService(s.Core).GetWallet(userID)
			if err != nil {
				return nil, nil, err
			}
			return &pre, wallet, nil
		}
		return nil, nil, NewAppError(409, "订单已通过其他方式支付")
	}
	if pre.Status == "processing" {
		return nil, nil, NewAppError(409, "订单正在处理，请稍后重试")
	}
	if pre.Status != "pending" {
		return nil, nil, NewAppError(409, "订单状态不允许支付")
	}
	if pre.PaymentMethod != "balance" {
		return nil, nil, NewAppError(400, "该订单不是余额支付订单")
	}
	if !NewPaymentService(s.Core).BalancePayEnabled() {
		return nil, nil, NewAppError(400, "余额支付未开启")
	}

	var order model.Order
	var wallet model.UserWallet
	var cards []model.Card
	var cardKeys string
	amountCents := YuanToCents(pre.TotalPrice)
	if amountCents <= 0 {
		return nil, nil, NewAppError(400, "订单金额无效")
	}
	err := withSQLiteRetry(func() error {
		return s.Core.DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("order_no = ?", orderNo).First(&order).Error; err != nil {
				if err == gorm.ErrRecordNotFound {
					return NewAppError(404, "订单不存在")
				}
				return err
			}
			if order.UserID != userID {
				return NewAppError(403, "无权操作此订单")
			}
			if order.Status == "processing" {
				return NewAppError(409, "订单正在处理，请稍后重试")
			}
			if order.Status != "pending" {
				return NewAppError(409, "订单状态不允许支付")
			}
			if order.PaymentMethod != "balance" {
				return NewAppError(400, "该订单不是余额支付订单")
			}
			var user model.User
			if err := tx.Select("id", "status").First(&user, userID).Error; err != nil {
				if err == gorm.ErrRecordNotFound {
					return NewAppError(404, "用户不存在")
				}
				return err
			}
			if user.Status != 1 {
				return NewAppError(403, "用户已被禁用")
			}
			walletPtr, err := EnsureWalletTx(tx, userID)
			if err != nil {
				return err
			}
			wallet = *walletPtr
			now := time.Now()
			// Claim the order first so only one request can ever proceed to debit.
			res := tx.Model(&model.Order{}).
				Where("order_no = ? AND status = ?", orderNo, "pending").
				Updates(map[string]any{"status": "processing", "payment_method": "balance", "update_time": now})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(409, "订单已被其他请求处理")
			}
			// Conditional debit: the database re-evaluates the balance predicate
			// while holding the row lock, so concurrent payments cannot overdraw.
			res = tx.Model(&model.UserWallet{}).
				Where("user_id = ? AND balance_cents >= ?", userID, amountCents).
				Updates(map[string]any{
					"balance_cents": gorm.Expr("balance_cents - ?", amountCents),
					"version":       gorm.Expr("version + 1"),
					"update_time":   now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(400, "余额不足")
			}
			if err := tx.Where("user_id = ?", userID).First(&wallet).Error; err != nil {
				return err
			}
			ledger := model.WalletTransaction{
				UserID: userID, Type: WalletTxPayment, AmountCents: -amountCents,
				BalanceAfterCents: wallet.BalanceCents, BizType: "order", BizNo: order.OrderNo,
				IdempotencyKey: "pay:" + order.OrderNo, OperatorType: "user",
				OperatorID: userID, OperatorName: order.Username, CreateTime: now,
			}
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
			duration, totalCount := orderCardSnapshot(&order)
			cardReq := model.CreateCardsRequest{
				Count: order.Quantity, CardType: order.CardType, Duration: duration,
				TotalCount: totalCount, VerifyMethod: "web", EncryptionType: "advanced",
				AllowReverify: 1, OrderNo: order.OrderNo,
			}
			cards, err = NewCardService(s.Core).CreateCardsInTx(tx, cardReq, "user", order.UserID, order.Username)
			if err != nil {
				return err
			}
			keys := make([]string, len(cards))
			for i, c := range cards {
				keys[i] = c.CardKey
			}
			cardKeys = strings.Join(keys, ",")
			res = tx.Model(&model.Order{}).
				Where("order_no = ? AND status = ?", orderNo, "processing").
				Updates(map[string]any{
					"status": "completed", "pay_time": now, "update_time": now, "card_keys": cardKeys,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(409, "订单完成状态更新失败，请重试")
			}
			order.Status = "completed"
			order.CardKeys = cardKeys
			order.PayTime = &now
			order.UpdateTime = &now
			order.PaymentMethod = "balance"
			return nil
		})
	})
	if err != nil {
		// If another concurrent request won the race and committed, report the
		// successful result rather than an error to the losing duplicate.
		var paid model.WalletTransaction
		if s.Core.DB.Where("idempotency_key = ?", "pay:"+orderNo).First(&paid).Error == nil {
			var current model.Order
			if s.Core.DB.Where("order_no = ?", orderNo).First(&current).Error == nil && current.Status == "completed" {
				walletPtr, wErr := NewWalletService(s.Core).GetWallet(userID)
				if wErr != nil {
					return nil, nil, wErr
				}
				return &current, walletPtr, nil
			}
		}
		return nil, nil, err
	}
	duration, totalCount := orderCardSnapshot(&order)
	cardReq := model.CreateCardsRequest{
		Count: order.Quantity, CardType: order.CardType, Duration: duration,
		TotalCount: totalCount, VerifyMethod: "web", EncryptionType: "advanced",
		AllowReverify: 1, OrderNo: order.OrderNo,
	}
	NewCardService(s.Core).notifyCardsCreated(cards, cardReq, order.Username)
	s.Core.Hooks.Dispatch("order.completed", map[string]any{"orderNo": order.OrderNo, "userId": order.UserID, "amount": order.TotalPrice})
	s.Core.Chain.Append(fmt.Sprintf("order.completed no=%s user=%d amount=%.2f pay=balance", order.OrderNo, order.UserID, order.TotalPrice))
	return &order, &wallet, nil
}

// CompleteOrder fulfils a pending order. It is kept for admin callers that do
// not have a payment trade number; payment callbacks should use
// CompleteOrderWithTradeNo so the gateway transaction is recorded.
func (s *OrderService) CompleteOrder(orderNo string) error {
	_, err := s.CompleteOrderWithTradeNo(orderNo, "")
	return err
}

// CompleteOrderWithTradeNo atomically claims a pending order and fulfils it in
// one transaction. It returns fulfilled=false for an idempotent replay and an
// error for any other non-pending state. Only the request that wins the
// status=pending -> processing claim is allowed to create cards.
func (s *OrderService) CompleteOrderWithTradeNo(orderNo, tradeNo string) (bool, error) {
	var order model.Order
	if err := s.Core.DB.Where("order_no = ?", orderNo).First(&order).Error; err != nil {
		return false, NewAppError(404, "订单不存在")
	}
	// Balance orders may only be completed by PayOrderWithBalance, which debits
	// the wallet and issues cards in one transaction. This guard also blocks the
	// admin "complete" action and epay callbacks from issuing them for free.
	if order.PaymentMethod == "balance" {
		return false, NewAppError(409, "余额订单请使用余额支付")
	}
	if order.Status == "completed" {
		return false, nil
	}
	if order.Status == "processing" {
		return false, NewAppError(409, "订单正在处理，请稍后重试")
	}
	if order.Status != "pending" {
		return false, NewAppError(409, "订单状态不允许完成")
	}

	tradeNo = strings.TrimSpace(tradeNo)
	now := time.Now()
	claim := map[string]any{"status": "processing", "update_time": now}
	if tradeNo != "" {
		claim["trade_no"] = tradeNo
	}
	res := s.Core.DB.Model(&model.Order{}).
		Where("order_no = ? AND status = ?", orderNo, "pending").
		Updates(claim)
	if res.Error != nil {
		// A unique trade_no conflict may mean a concurrent callback already
		// completed this payment. Treat that as an idempotent replay when it
		// points at a completed order; otherwise surface the database error.
		if tradeNo != "" {
			var existing model.Order
			if err := s.Core.DB.Where("trade_no = ?", tradeNo).First(&existing).Error; err == nil {
				// Same order: a concurrent callback already owns this trade number.
				// Different order: never treat the payment as a replay for this one.
				if existing.OrderNo == orderNo {
					return false, nil
				}
			}
		}
		return false, res.Error
	}
	if res.RowsAffected != 1 {
		var current model.Order
		if err := s.Core.DB.Where("order_no = ?", orderNo).First(&current).Error; err == nil && current.Status == "completed" {
			return false, nil
		}
		return false, NewAppError(409, "订单已被其他请求处理")
	}

	var cards []model.Card
	var cardKeys string
	duration, totalCount := orderCardSnapshot(&order)
	cardReq := model.CreateCardsRequest{
		Count: order.Quantity, CardType: order.CardType, Duration: duration, TotalCount: totalCount,
		VerifyMethod: "web", EncryptionType: "advanced", AllowReverify: 1, OrderNo: order.OrderNo,
	}
	err := s.Core.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		cards, err = NewCardService(s.Core).CreateCardsInTx(tx, cardReq, "user", order.UserID, order.Username)
		if err != nil {
			return err
		}
		keys := make([]string, len(cards))
		for i, c := range cards {
			keys[i] = c.CardKey
		}
		cardKeys = strings.Join(keys, ",")
		res := tx.Model(&model.Order{}).
			Where("order_no = ? AND status = ?", orderNo, "processing").
			Updates(map[string]any{
				"status": "completed", "pay_time": now, "update_time": now, "card_keys": cardKeys,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return NewAppError(409, "订单完成状态更新失败，请重试")
		}
		return nil
	})
	if err != nil {
		// Release the claim so a transient failure (for example a deadlock or
		// a card-generation validation error) does not strand a paid order in
		// processing forever. The payment gateway will retry.
		reset := s.Core.DB.Model(&model.Order{}).
			Where("order_no = ? AND status = ?", orderNo, "processing").
			Updates(map[string]any{"status": "pending", "trade_no": nil, "update_time": time.Now()})
		if reset.Error != nil {
			return false, fmt.Errorf("%w (reset order status: %v)", err, reset.Error)
		}
		return false, err
	}

	order.Status = "completed"
	order.CardKeys = cardKeys
	order.PayTime = &now
	order.UpdateTime = &now
	NewCardService(s.Core).notifyCardsCreated(cards, cardReq, order.Username)
	s.Core.Hooks.Dispatch("order.completed", map[string]any{"orderNo": order.OrderNo, "userId": order.UserID, "amount": order.TotalPrice})
	s.Core.Chain.Append(fmt.Sprintf("order.completed no=%s user=%d amount=%.2f trade_no=%s", order.OrderNo, order.UserID, order.TotalPrice, tradeNo))
	return true, nil
}

func (s *OrderService) Search(orderID, username, status, cardType, startTime, endTime string) []model.Order {
	q := s.Core.DB.Model(&model.Order{})
	if orderID != "" {
		q = q.Where("order_no LIKE ?", "%"+orderID+"%")
	}
	if username != "" {
		q = q.Where("username LIKE ?", "%"+username+"%")
	}
	if status != "" && status != "all" {
		q = q.Where("status = ?", status)
	}
	if cardType != "" && cardType != "all" {
		q = q.Where("card_type = ?", cardType)
	}
	if startTime != "" {
		q = q.Where("create_time >= ?", startTime+" 00:00:00")
	}
	if endTime != "" {
		q = q.Where("create_time <= ?", endTime+" 23:59:59")
	}
	var rows []model.Order
	q.Order("create_time DESC").Find(&rows)
	return rows
}

func (s *OrderService) ByUser(userID uint) []model.Order {
	var rows []model.Order
	s.Core.DB.Where("user_id = ?", userID).Order("create_time DESC").Find(&rows)
	return rows
}

func (s *OrderService) UpdateStatus(orderNo, status string) error {
	// Marking a pending order completed must also issue its cards. Doing a
	// bare status UPDATE here would silently produce a paid order with no
	// card_keys, which is exactly what an admin "完成" action must avoid.
	if status == "completed" {
		return s.CompleteOrder(orderNo)
	}
	if status == "refunded" {
		var order model.Order
		if err := s.Core.DB.Where("order_no = ?", orderNo).First(&order).Error; err != nil {
			return NewAppError(404, "订单不存在")
		}
		if order.PaymentMethod == "balance" {
			return NewAppError(409, "余额订单请使用退款接口")
		}
	}
	now := time.Now()
	res := s.Core.DB.Model(&model.Order{}).Where("order_no = ?", orderNo).
		Updates(map[string]any{"status": status, "update_time": now})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return NewAppError(404, "订单不存在")
	}
	return nil
}

func (s *OrderService) RevenueStats(days int) []map[string]any {
	type row struct {
		Date   string
		Amount float64
		Count  int
	}
	var rows []row
	s.Core.DB.Model(&model.Order{}).Select("DATE(create_time) as date, SUM(total_price) as amount, COUNT(*) as count").
		Where("create_time >= ? AND status = 'completed'", time.Now().AddDate(0, 0, -days)).
		Group("DATE(create_time)").Order("date ASC").Scan(&rows)
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		out[i] = map[string]any{"date": r.Date, "amount": r.Amount, "count": r.Count}
	}
	return out
}
