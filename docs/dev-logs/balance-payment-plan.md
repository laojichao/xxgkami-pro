# 余额支付功能实施规划（xxgkami）

- 文档状态：规划草案（本轮未修改任何业务源码、未部署、未提交 git）
- 调研范围：`backend-go`（Go 1.25 + Gin + GORM + SQLite/MySQL）与 `src`（Vue 3 + Vite + Element Plus）
- 目标：新增“用户账户余额支付订单”，复用现有订单快照、`trade_no` 唯一索引、`CompleteOrderWithTradeNo` 的原子抢占与事务发卡机制，并保持 epay 支付完全兼容。

---

## 0. 推荐方案（结论先行）

1. **余额独立建表**：新增 `user_wallets`（余额快照）+ `wallet_transactions`（不可变流水账），不直接把 `balance` 字段加到 `users` 表。余额用 **整数分（int64 cents）** 存储，展示层再转元。
2. **余额支付是一个独立事务**：校验登录/归属/订单状态/支付方式 → 事务内抢占订单 `pending → processing` → 条件 UPDATE 扣余额（`WHERE balance_cents >= ?`，防负数/防并发双花）→ 写唯一幂等流水 → 复用 `CreateCardsInTx` 发卡 → `processing → completed`。任一步失败整体回滚，余额自动恢复，订单保持 `pending`。
3. **不把余额支付塞进 `CompleteOrderWithTradeNo`**：保留该方法给 epay/管理员使用，并增加“余额订单禁止走 epay/管理员直接完成”的守卫；余额支付新增 `PayOrderWithBalance(userID, orderNo)`，在同一事务内完成扣款+发卡+完成。
4. **支付方式在订单创建时确定**：`orders.payment_method = "balance"`。`CreateOrderAs` 的在线下单开关从“仅 epay”改为“epay 或余额支付开启”；余额支付使用独立开关，epay 关闭时余额支付仍可用。
5. **充值分阶段**：一期只做“管理员调账 + 余额支付”；二期再做“用户用 epay 充值”（新增 `recharge_orders`，复用 epay 签名/回调，独立回调地址）。这样首期风险最小，不触碰现有支付回调主链路。
6. **所有开关默认关闭**：`balance_enabled` / `balance_pay_enabled` / `balance_recharge_enabled` 默认 `false`，旧订单、旧用户、epay 行为零变化；前端根据公开 settings 隐藏入口。
7. **权限建议**：管理员可查看余额与流水；**调账/退款仅 `super_admin`**（或 admin 受单笔限额、super_admin 不限，需产品确认）。所有资金操作写 `wallet_transactions` + `operation_logs` 双审计。

---

## 1. 现状梳理

### 1.1 现有 epay 支付链路

| 环节 | 代码位置 | 现状 |
|---|---|---|
| 支付可用判断 | `backend-go/internal/service/payment.go:22` `IsEnabled()` | 要求 `payment_enabled=="true"` 且 `epay_api_url/epay_pid/epay_key` 均非空 |
| 生成支付 URL | `payment.go:32` `CreatePaymentURL(order, paymentMethod)` | `out_trade_no=order.OrderNo`，`money=fmt.Sprintf("%.2f", order.TotalPrice)`，MD5 签名 |
| 回调验签/完成订单 | `payment.go:99` `HandleNotify(params)` | 验签 → `trade_status=="TRADE_SUCCESS"` → 校验 `pid` → 按 `order_no` 查单 → 金额误差 >0.009 拒绝 → `CompleteOrderWithTradeNo(orderNo, tradeNo)`（`payment.go:131`） |
| 发起支付接口 | `backend-go/internal/handler/system.go:182` `PaymentPay` | 必须登录；订单归属校验；仅 `pending`；返回 `{success, payUrl}` |
| 回调接口 | `system.go:216` `PaymentNotify`、`system.go:238` `PaymentReturn` | 文本 `success/fail`；return 302 到 `/#/user?payment=success|pending` |
| 路由 | `backend-go/internal/handler/handler.go:277` | `POST /api/payment/pay`、`GET|POST /api/payment/notify`、`GET|POST /api/payment/return` |

### 1.2 订单状态机

当前实际状态：

```
pending ──(epay 回调 / 管理员完成)──> processing ──(事务发卡成功)──> completed
   │
   ├──(创建支付 URL 失败)──> failed
   ├──(删除用户)──────────> cancelled
   └──(管理员 UpdateStatus 可写任意值，包括 refunded)
```

关键实现：

- `backend-go/internal/service/order.go:29` `CreateOrderAs(req, isAdmin)`：
  - 服务端定价：`pricingId` 查 `card_pricing`，否则 `fallbackPrice`；`duration/total_count/unit_price/total_price` 全部服务端快照。
  - 数量限制：非管理员 ≤5，管理员 ≤100。
  - 只有 `payment_enabled` 为真或管理员才允许在线下单（`order.go:86-89`）。
  - `!paymentEnabled && isAdmin` 时走“管理员免支付发卡”路径（`order.go:96-135`）。
  - 订单号：`ORD + UnixMilli + 16hex`，32 位，唯一冲突重试 5 次（`order.go:150-184`）。
- `order.go:246` `CompleteOrderWithTradeNo(orderNo, tradeNo) (bool, error)`：
  - `completed` → `(false, nil)` 幂等；`processing` → 409；非 `pending` → 409。
  - `UPDATE orders SET status='processing', trade_no=? WHERE order_no=? AND status='pending'` 抢占。
  - `trade_no` 唯一冲突时按 `trade_no` 反查：同订单号视为幂等，不同订单号返回错误。
  - 事务内 `CreateCardsInTx` + `UPDATE status='completed', pay_time, card_keys WHERE status='processing'`。
  - 失败把订单重置回 `pending`、`trade_no=NULL`（`order.go:328-334`）。
  - 成功后 `notifyCardsCreated` + `Hooks.Dispatch("order.completed")` + `Chain.Append`。
- `order.go:378` `UpdateStatus(orderNo, status)`：`completed` 走 `CompleteOrder`（即 `CompleteOrderWithTradeNo(orderNo,"")`），其他状态直接 UPDATE。

### 1.3 发卡流程

`backend-go/internal/service/card.go:65` `CreateCardsInTx(tx, req, creatorType, creatorID, creatorName)`：

- 校验数量/时长/次数；订单发卡固定 `VerifyMethod="web"`、`EncryptionType="advanced"`、`AllowReverify=1`、`OrderNo=订单号`。
- 卡号 32 位大写 hex；高级加密单次 ≤100；全局 `cardUseMu` 串行核销。
- 事务内创建 `cards` / `card_cipher` / `card_status`；提交后由调用方 `notifyCardsCreated`。

### 1.4 用户模型

`backend-go/internal/model/models.go:24` `User`（table `users`）：`ID/Username/Email/Password/Nickname/Avatar/Phone/Status/EmailVerified/TenantID/…`，**没有余额字段**。`User` 的 JSON 会直接出现在管理员用户列表响应中，因此不建议把余额直接挂到 `User` 上（会改变现有响应结构且难以审计）。

### 1.5 前端入口

- 用户购买页：`src/components/UserPage.vue`
  - 购买 UI 在 288-476 行（时间卡/次数卡两张卡、数量、前端算总价、支付方式 `alipay/wxpay/qqpay`）。
  - 购买逻辑 `purchaseCard()` 在 1275-1361 行：确认框 → `orderApi.createOrder` → 若有 `paymentUrl` 直接 `window.location.href` 跳转 epay；否则当免支付成功处理。
  - 订单轮询 `pollOrderStatus()` 在 1058 行（3 秒一次，最多 20 次）。
  - 订单列表映射在 953-977 行；状态文案在 1363-1385 行。
  - 用户信息 `userInfo` 在 704-710 行，仅 `id/username/avatar/email/phone`。
  - 侧边菜单 index：`dashboard/card-query/usage-records/my-cards/purchase-cards/profile/settings`。
- 管理端订单：`src/components/OrdersManagePage.vue`（支付方式列 207/350 行；pending 操作“完成”220 行、“失败”228 行；`updateOrderStatus` 643-666 行）。
- 管理端用户：`src/components/UserManagePage.vue`（用户卡片、创建/编辑弹窗 132-163 行；`userApi` 调用）。
- 管理端定价：`src/components/PricingManagePage.vue`（`pricingApi` CRUD）。
- 管理端设置：`src/components/SettingsPage.vue`（支付设置 98-124 行，默认值 470-476 行）。
- API 封装：`src/services/api.js`（`orderApi` 653-696 行、`paymentApi` 896-906 行、`pricingApi` 747-771 行）。
- 管理端壳：`src/components/Dashboard.vue` 以 `activeTab` 切换各管理页。

### 1.6 余额支付应插入的位置

| 插入点 | 现有代码 | 余额支付改造 |
|---|---|---|
| 下单开关 | `CreateOrderAs` `order.go:86-89` | 在线支付开关改为 `epayEnabled \|\| balancePayEnabled`；余额方式需 `balancePayEnabled` |
| 支付方式 | `CreateOrderRequest.paymentMethod` `dto.go:61` | 允许 `"balance"`；后端校验开关，前端只在开启时展示 |
| 支付执行 | `handler/system.go:182 PaymentPay` | 新增 `POST /api/payment/balance`，不复用 epay `payUrl` |
| 订单完成 | `CompleteOrderWithTradeNo` `order.go:246` | 新增独立的余额支付事务；给旧方法加“余额订单禁止直接完成”守卫 |
| 订单状态 | `UpdateStatus` `order.go:378` | 禁止管理员把余额订单直接改为 `completed/refunded`，必须走专用接口 |
| 发卡 | `CreateCardsInTx` `card.go:65` | 直接复用，不改变 |
| 用户模型 | `models.go:24 User` | 新增 `UserWallet` / `WalletTransaction`，不污染 User JSON |
| 设置 | `settings_validate.go:19`、`core.go:61` | 新增余额相关 settings 键、公开白名单、seed 默认值 |
| 前端 | `UserPage.vue` / `SettingsPage.vue` / `OrdersManagePage.vue` / `UserManagePage.vue` / `api.js` | 新增余额展示、支付方式、钱包页、调账/退款 UI |

### 1.7 不能破坏的契约

1. epay：`out_trade_no = order_no`、金额校验、`pid` 校验、`trade_no` 唯一、回调幂等。
2. 订单：`order_no` 32 位唯一；价格只信服务端；`duration/total_count` 快照；`total_price` 不被客户端覆盖。
3. `CompleteOrderWithTradeNo` 的 `(fulfilled bool, err error)` 语义、`processing` 抢占、失败回滚 `pending`。
4. 管理员免支付发卡路径只对管理员开放，非管理员在支付关闭时不能免费发卡。
5. 响应结构：`POST /api/orders` 的 `{success,message,data,paymentUrl}` 保持不变（只做加法）。
6. `settings/save` 只接受 `settingsSchema` 白名单内的键；新增设置项必须同步 schema，否则整次保存会失败。
7. `SettingsService.Public()` 白名单决定匿名页面能看到的开关；余额开关必须加入，否则前端无法判断展示。
8. `allModels()` 必须加入新模型，否则 `AutoMigrate` 不会建表。

---

## 2. 数据模型

### 2.1 方案对比

| 方案 | 优点 | 缺点 | 结论 |
|---|---|---|---|
| A. `users.balance` 单字段 | 改动最小 | 无流水/无审计/难对账；直接暴露在管理员用户 JSON；并发扣款只能靠条件 UPDATE；退款/调账无凭证 | 不推荐 |
| B. `user_wallets` + `wallet_transactions` | 余额快照与流水分离；可审计、可对账、可幂等；不污染 User 响应；支持充值/退款/调账 | 多两张表、需要事务编排 | **推荐** |
| C. 只建 ledger，余额每次 SUM | 绝对一致 | 每次查询聚合，性能差；并发扣款需锁全表 | 不推荐 |

推荐 B：`user_wallets` 是“当前余额缓存”，`wallet_transactions` 是“不可变事实账”；两者在同一事务内更新，定期对账。

### 2.2 GORM 模型草案

追加到 `backend-go/internal/model/models.go`：

```go
// UserWallet is the current balance snapshot for a user. Amounts are integer
// cents to avoid floating-point drift. The ledger (WalletTransaction) is the
// source of truth; this row is the atomically updated cache used for payments.
type UserWallet struct {
	ID           uint       `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID       uint       `gorm:"column:user_id;uniqueIndex;not null" json:"userId"`
	TenantID     uint       `gorm:"column:tenant_id;default:1;index" json:"tenantId"`
	BalanceCents int64      `gorm:"column:balance_cents;not null;default:0" json:"balanceCents"`
	Version      int64      `gorm:"column:version;not null;default:0" json:"version"`
	CreateTime   *time.Time `gorm:"column:create_time" json:"createTime"`
	UpdateTime   *time.Time `gorm:"column:update_time" json:"updateTime"`
}

func (UserWallet) TableName() string { return "user_wallets" }

// WalletTransaction is an immutable double-entry-style ledger row. AmountCents
// is signed: credit (recharge/refund/admin credit) is positive, debit
// (order payment/admin debit) is negative. IdempotencyKey is globally unique so
// a retried request can never apply the same money movement twice.
type WalletTransaction struct {
	ID                uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID            uint      `gorm:"column:user_id;index;not null" json:"userId"`
	Type              string    `gorm:"column:type;size:20;index;not null" json:"type"` // recharge/payment/refund/admin_adjust
	AmountCents       int64     `gorm:"column:amount_cents;not null" json:"amountCents"`
	BalanceAfterCents int64     `gorm:"column:balance_after_cents;not null" json:"balanceAfterCents"`
	BizType           string    `gorm:"column:biz_type;size:30;index" json:"bizType"` // order/recharge/manual
	BizNo             string    `gorm:"column:biz_no;size:64;index" json:"bizNo"`
	IdempotencyKey    string    `gorm:"column:idempotency_key;size:128;uniqueIndex;not null" json:"-"`
	TradeNo           string    `gorm:"column:trade_no;size:64" json:"tradeNo,omitempty"`
	Remark            string    `gorm:"column:remark;size:255" json:"remark"`
	OperatorType      string    `gorm:"column:operator_type;size:20;default:system" json:"operatorType"` // user/admin/system
	OperatorID        uint      `gorm:"column:operator_id;default:0" json:"operatorId"`
	OperatorName      string    `gorm:"column:operator_name;size:100" json:"operatorName"`
	CreateTime        time.Time `gorm:"column:create_time;index" json:"createTime"`
}

func (WalletTransaction) TableName() string { return "wallet_transactions" }

// RechargeOrder is only needed in Phase 5 (user top-up through epay). It is
// intentionally separate from Order so the existing order/payment contract is
// untouched.
type RechargeOrder struct {
	ID            uint       `gorm:"primaryKey;autoIncrement" json:"id"`
	RechargeNo    string     `gorm:"column:recharge_no;size:32;uniqueIndex;not null" json:"rechargeNo"`
	UserID        uint       `gorm:"column:user_id;index;not null" json:"userId"`
	AmountCents   int64      `gorm:"column:amount_cents;not null" json:"amountCents"`
	Status        string     `gorm:"column:status;size:20;default:pending;index" json:"status"`
	PaymentMethod string     `gorm:"column:payment_method;size:30;default:alipay" json:"paymentMethod"`
	TradeNo       *string    `gorm:"column:trade_no;size:64;uniqueIndex" json:"tradeNo,omitempty"`
	CreateTime    *time.Time `gorm:"column:create_time" json:"createTime"`
	PayTime       *time.Time `gorm:"column:pay_time" json:"payTime"`
	UpdateTime    *time.Time `gorm:"column:update_time" json:"updateTime"`
	ExpireTime    *time.Time `gorm:"column:expire_time" json:"expireTime"`
}

func (RechargeOrder) TableName() string { return "recharge_orders" }
```

`store.go` 的 `allModels()` 追加：

```go
&model.UserWallet{}, &model.WalletTransaction{}, &model.RechargeOrder{},
```

### 2.3 迁移 SQL 草案（SQLite / MySQL）

> 生产建议：优先使用 GORM `AutoMigrate`（项目现有机制）建表；以下 SQL 用于 DBA 审核、手工迁移和 MySQL 5.6 兼容核对。MySQL 5.6/8 均可执行，避免使用 `CHECK`（5.6 不支持）和表达式默认值。

**MySQL（InnoDB, utf8mb4）**

```sql
CREATE TABLE IF NOT EXISTS `user_wallets` (
  `id` bigint unsigned NOT NULL AUTO_INCREMENT,
  `user_id` int NOT NULL,
  `tenant_id` bigint NOT NULL DEFAULT 1,
  `balance_cents` bigint NOT NULL DEFAULT 0,
  `version` bigint NOT NULL DEFAULT 0,
  `create_time` datetime NULL,
  `update_time` datetime NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_user_wallets_user_id` (`user_id`),
  KEY `idx_user_wallets_tenant_id` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS `wallet_transactions` (
  `id` bigint unsigned NOT NULL AUTO_INCREMENT,
  `user_id` int NOT NULL,
  `type` varchar(20) NOT NULL,
  `amount_cents` bigint NOT NULL,
  `balance_after_cents` bigint NOT NULL,
  `biz_type` varchar(30) NOT NULL DEFAULT '',
  `biz_no` varchar(64) NOT NULL DEFAULT '',
  `idempotency_key` varchar(128) NOT NULL,
  `trade_no` varchar(64) NULL,
  `remark` varchar(255) NOT NULL DEFAULT '',
  `operator_type` varchar(20) NOT NULL DEFAULT 'system',
  `operator_id` int NOT NULL DEFAULT 0,
  `operator_name` varchar(100) NOT NULL DEFAULT '',
  `create_time` datetime NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_wallet_tx_idempotency` (`idempotency_key`),
  KEY `idx_wallet_tx_user_time` (`user_id`, `create_time`),
  KEY `idx_wallet_tx_biz` (`biz_type`, `biz_no`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS `recharge_orders` (
  `id` bigint unsigned NOT NULL AUTO_INCREMENT,
  `recharge_no` varchar(32) NOT NULL,
  `user_id` int NOT NULL,
  `amount_cents` bigint NOT NULL,
  `status` varchar(20) NOT NULL DEFAULT 'pending',
  `payment_method` varchar(30) NOT NULL DEFAULT 'alipay',
  `trade_no` varchar(64) NULL,
  `create_time` datetime NULL,
  `pay_time` datetime NULL,
  `update_time` datetime NULL,
  `expire_time` datetime NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_recharge_no` (`recharge_no`),
  UNIQUE KEY `uk_recharge_trade_no` (`trade_no`),
  KEY `idx_recharge_user` (`user_id`),
  KEY `idx_recharge_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

**SQLite**

```sql
CREATE TABLE IF NOT EXISTS user_wallets (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  tenant_id INTEGER NOT NULL DEFAULT 1,
  balance_cents INTEGER NOT NULL DEFAULT 0,
  version INTEGER NOT NULL DEFAULT 0,
  create_time DATETIME,
  update_time DATETIME
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_user_wallets_user_id ON user_wallets(user_id);
CREATE INDEX IF NOT EXISTS idx_user_wallets_tenant_id ON user_wallets(tenant_id);

CREATE TABLE IF NOT EXISTS wallet_transactions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  type VARCHAR(20) NOT NULL,
  amount_cents INTEGER NOT NULL,
  balance_after_cents INTEGER NOT NULL,
  biz_type VARCHAR(30) NOT NULL DEFAULT '',
  biz_no VARCHAR(64) NOT NULL DEFAULT '',
  idempotency_key VARCHAR(128) NOT NULL,
  trade_no VARCHAR(64),
  remark VARCHAR(255) NOT NULL DEFAULT '',
  operator_type VARCHAR(20) NOT NULL DEFAULT 'system',
  operator_id INTEGER NOT NULL DEFAULT 0,
  operator_name VARCHAR(100) NOT NULL DEFAULT '',
  create_time DATETIME NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_wallet_tx_idempotency ON wallet_transactions(idempotency_key);
CREATE INDEX IF NOT EXISTS idx_wallet_tx_user_time ON wallet_transactions(user_id, create_time);
CREATE INDEX IF NOT EXISTS idx_wallet_tx_biz ON wallet_transactions(biz_type, biz_no);

CREATE TABLE IF NOT EXISTS recharge_orders (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  recharge_no VARCHAR(32) NOT NULL,
  user_id INTEGER NOT NULL,
  amount_cents INTEGER NOT NULL,
  status VARCHAR(20) NOT NULL DEFAULT 'pending',
  payment_method VARCHAR(30) NOT NULL DEFAULT 'alipay',
  trade_no VARCHAR(64),
  create_time DATETIME,
  pay_time DATETIME,
  update_time DATETIME,
  expire_time DATETIME
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_recharge_no ON recharge_orders(recharge_no);
CREATE UNIQUE INDEX IF NOT EXISTS uk_recharge_trade_no ON recharge_orders(trade_no);
CREATE INDEX IF NOT EXISTS idx_recharge_user ON recharge_orders(user_id);
CREATE INDEX IF NOT EXISTS idx_recharge_status ON recharge_orders(status);
```

**存量用户回填（可选；懒创建也可）**

```sql
-- MySQL
INSERT INTO user_wallets (user_id, tenant_id, balance_cents, version, create_time, update_time)
SELECT u.id, u.tenant_id, 0, 0, NOW(), NOW()
FROM users u LEFT JOIN user_wallets w ON w.user_id = u.id
WHERE w.id IS NULL;

-- SQLite
INSERT INTO user_wallets (user_id, tenant_id, balance_cents, version, create_time, update_time)
SELECT u.id, u.tenant_id, 0, 0, datetime('now','localtime'), datetime('now','localtime')
FROM users u LEFT JOIN user_wallets w ON w.user_id = u.id
WHERE w.id IS NULL;
```

### 2.4 金额精度

- 数据库/领域层统一 **int64 分**；`CardPricing.Price` / `Order.TotalPrice` 仍是 `decimal(10,2)` / float64，只在下单与支付边界换算一次。
- 换算函数放在 `service` 包：

```go
func YuanToCents(v float64) int64 {
	return int64(math.Round(v * 100))
}
func CentsToYuan(v int64) float64 { return float64(v) / 100 }
func FormatCents(v int64) string  { return fmt.Sprintf("%.2f", float64(v)/100) }
```

- 下单时 `TotalPrice = unitPrice * quantity`，价格表本身两位小数，`math.Round` 不会引入歧义；禁止用 float 做余额加减。
- API 同时返回 `balanceCents`（int64）和 `balance`（"123.45" 字符串），前端比较用 cents，展示用字符串。
- 上限保护：单笔充值/调账/余额均设上限（默认见 4.4），防止 int64 溢出与异常资金。

### 2.5 索引与约束设计意图

| 约束 | 作用 |
|---|---|
| `user_wallets.user_id` UNIQUE | 一个用户一条余额快照；并发首次创建由唯一索引兜底 |
| `wallet_transactions.idempotency_key` UNIQUE | 同一业务动作（支付/退款/充值/调账）只能入账一次 |
| `(user_id, create_time)` 索引 | 用户流水分页 |
| `(biz_type, biz_no)` 索引 | 按订单/充值单反查流水 |
| `recharge_orders.recharge_no` UNIQUE | 充值单号唯一，作为 epay `out_trade_no` |
| `recharge_orders.trade_no` UNIQUE（可空） | 同一网关交易号不能重复入账；MySQL/SQLite 均允许多个 NULL |

---

## 3. 核心流程

### 3.1 余额支付订单的创建

`POST /api/orders`：

1. 前端选择 `paymentMethod = "balance"`。
2. 后端 `CreateOrderAs`：
   - `epayEnabled := PaymentService.IsEnabled()`
   - `balanceEnabled := PaymentService.BalancePayEnabled()`（`balance_enabled && balance_pay_enabled`）
   - 校验：`paymentMethod=="balance"` 时必须 `balanceEnabled`，否则 400 “余额支付未开启”。
   - 在线下单开关：`epayEnabled || balanceEnabled`；两者都关且非管理员 → 403（保留原提示）。
   - 管理员免支付发卡路径仅在 `!epayEnabled && !balanceEnabled` 时保留（避免余额开启后管理员下单被误免费发卡）。
   - 价格、规格、`duration/total_count` 仍走现有服务端逻辑，客户端 `unitPrice` 继续忽略。
   - 订单创建为 `pending`，`payment_method="balance"`。
3. Handler `CreateOrder`（`backend-go/internal/handler/orders.go:10`）：
   - 若 `order.PaymentMethod == "balance"`：**不调用** `CreatePaymentURL`，返回 `paymentUrl:""`；前端拿到订单号后调用余额支付接口。
   - 其他方式保持现有 epay 逻辑。

### 3.2 余额支付事务（核心）

建议新增 `backend-go/internal/service/order.go`：

```go
// PayOrderWithBalance atomically pays a pending balance order: it claims the
// order, debits the wallet with a conditional UPDATE (never below zero), writes
// the unique ledger row, issues cards and completes the order in one DB
// transaction. Any failure rolls everything back, leaving the order pending.
func (s *OrderService) PayOrderWithBalance(userID uint, orderNo string) (*model.Order, *model.UserWallet, error)
```

事务步骤（严格按顺序）：

1. **加载并校验订单**（事务内）：
   - 按 `order_no` 查订单；不存在 → 404。
   - `order.UserID != userID` → 403 “无权操作此订单”。
   - `order.Status == "completed"`：
     - 若存在 `wallet_transactions` 中 `idempotency_key = "pay:"+orderNo` 的记录 → 幂等成功，返回当前订单与余额。
     - 否则 → 409 “订单已通过其他方式支付”。
   - `order.Status == "processing"` → 409 “订单正在处理，请稍后重试”。
   - `order.Status != "pending"` → 409 “订单状态不允许支付”。
   - `order.PaymentMethod != "balance"` → 400 “该订单不是余额支付订单”。
   - 校验用户 `status=1`（禁用用户不能支付；可在 service 查 `users`）。
2. **计算金额**：`amountCents := YuanToCents(order.TotalPrice)`；`amountCents <= 0` → 400 “订单金额无效”；可选校验 `balance_max_pay_cents`。
3. **保证钱包行存在**（事务内 upsert）：
   ```go
   w := model.UserWallet{UserID: userID, BalanceCents: 0, CreateTime: &now, UpdateTime: &now}
   tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&w)
   // 重新读取，处理并发首建
   tx.Where("user_id = ?", userID).First(&w)
   ```
4. **抢占订单**：
   ```go
   res := tx.Model(&model.Order{}).
       Where("order_no = ? AND status = ?", orderNo, "pending").
       Updates(map[string]any{
           "status": "processing", "payment_method": "balance",
           "update_time": now,
       })
   if res.RowsAffected != 1 { return NewAppError(409, "订单已被其他请求处理") }
   ```
5. **条件扣余额（防负数/防双花）**：
   ```go
   res = tx.Model(&model.UserWallet{}).
       Where("user_id = ? AND balance_cents >= ?", userID, amountCents).
       Updates(map[string]any{
           "balance_cents": gorm.Expr("balance_cents - ?", amountCents),
           "version":       gorm.Expr("version + 1"),
           "update_time":   now,
       })
   if res.RowsAffected != 1 { return NewAppError(400, "余额不足") }
   ```
   - 该 UPDATE 在 MySQL InnoDB 下对钱包行加锁并重新判断条件；SQLite 单写者串行化。无需 `SELECT ... FOR UPDATE`。
6. **读取扣后余额**并写唯一流水：
   ```go
   tx.Where("user_id = ?", userID).First(&wallet)
   ledger := model.WalletTransaction{
       UserID: userID, Type: "payment", AmountCents: -amountCents,
       BalanceAfterCents: wallet.BalanceCents,
       BizType: "order", BizNo: order.OrderNo,
       IdempotencyKey: "pay:" + order.OrderNo,
       OperatorType: "user", OperatorID: userID, OperatorName: order.Username,
       CreateTime: now,
   }
   if err := tx.Create(&ledger).Error; err != nil {
       if isDuplicateKeyError(err) { return NewAppError(409, "订单已支付，请勿重复提交") }
       return err
   }
   ```
7. **发卡**：复用 `CreateCardsInTx(tx, cardReq, "user", order.UserID, order.Username)`，`cardReq` 与 `CompleteOrderWithTradeNo` 内一致。
8. **完成订单**：
   ```go
   res = tx.Model(&model.Order{}).
       Where("order_no = ? AND status = ?", orderNo, "processing").
       Updates(map[string]any{
           "status": "completed", "pay_time": now, "update_time": now, "card_keys": cardKeys,
       })
   if res.RowsAffected != 1 { return NewAppError(409, "订单完成状态更新失败，请重试") }
   ```
9. 事务提交后（**不可在事务内**）：`notifyCardsCreated(cards, ...)`、`Hooks.Dispatch("order.completed")`、`Chain.Append`，与现有 `CompleteOrderWithTradeNo` 保持一致。

错误处理：

- 任何一步返回 error → `gorm` 自动回滚，余额、流水、订单状态全部恢复；订单保持 `pending`。
- 提交成功后响应丢失 → 客户端重试：第 1 步检测到 `completed` 且 `pay:` 流水存在 → 返回成功（幂等），不会二次扣款。
- 并发 epay 回调：若 epay 先完成订单，余额事务第 4 步 `RowsAffected=0` → 回滚 → 409 “订单已被其他请求处理/已支付”；若余额事务先抢占，epay 回调看到 `processing` → 409，网关稍后重试；余额完成后再回调看到 `completed` → 幂等成功。
- 发卡失败（如规格异常）→ 整体回滚，余额不丢；返回 500/409，订单仍可重试。

### 3.3 与 `CompleteOrderWithTradeNo` 的关系

- **保留** `CompleteOrderWithTradeNo` 作为 epay 与管理员完成的唯一入口，不改变其签名与幂等语义。
- 在方法开头增加守卫：
  ```go
  if order.PaymentMethod == "balance" {
      return false, NewAppError(409, "余额订单请使用余额支付")
  }
  ```
  防止 `PaymentPay` / 管理员“完成”按钮 / `UpdateStatus("completed")` 绕过扣款免费发卡。
- 若产品需要“管理员强制完成余额订单（线下已收款）”，单独实现 `AdminForceCompleteBalanceOrder(orderNo, admin, reason)`：
  - 不发卡前先写一条 `type=admin_adjust` 或 `type=payment`、`operator_type=admin` 的流水（金额可为负或 0，取决于是否扣余额）；
  - 明确审计与权限，不与普通 `CompleteOrder` 混用。
- 管理员退款的 `UpdateStatus` 同样加守卫：余额订单不允许直接写 `refunded`，必须走 `POST /api/admin/orders/:orderNo/refund`。

### 3.4 重复请求 / 超时 / 失败回滚

| 场景 | 行为 |
|---|---|
| 同一订单重复点击支付 | 第一次成功；第二次看到 `completed` + `pay:<orderNo>` 流水 → 幂等成功，不重复扣款 |
| 两个请求并发支付同一订单 | 第 4 步条件 UPDATE 只有一个 `RowsAffected=1`；另一个回滚 → 409（或重试后幂等成功） |
| 同一用户并发支付两笔订单，余额只够一笔 | 钱包行条件 UPDATE 串行化；第二笔 `RowsAffected=0` → 400 “余额不足”，余额不为负 |
| 支付事务提交前进程崩溃 | 数据库回滚，订单仍 `pending`，余额未变 |
| 支付事务提交后响应丢失 | 数据一致（已扣款/已发卡/已完成）；重试幂等成功 |
| 发卡失败 | 事务回滚，余额恢复，订单 `pending`，可重试 |
| 订单创建成功但未支付 | 保持 `pending`；现有系统没有 pending 过期机制，余额支付不需要预冻结，因此无资金风险 |
| epay 与余额同时支付 | 订单状态抢占保证只有一方能完成；另一方失败/幂等 |

### 3.5 订单状态机（改造后）

```
pending ──余额支付事务（抢占+扣款+发卡）──> processing ──> completed
   │                                                        │
   ├──epay 回调 / 管理员完成（非余额订单）──> processing ──> completed
   │                                                        │
   ├──创建支付 URL 失败──> failed                            ├──余额退款接口──> refunded
   └──删除用户──> cancelled                                  └──（余额订单禁止直接改 completed/refunded）
```

新增约束：

- `payment_method="balance"` 的订单：
  - 只能由 `PayOrderWithBalance` 完成；
  - 只能由 `RefundBalanceOrder` 退款；
  - `PaymentPay` 拒绝（400 “该订单为余额支付订单，请使用余额支付”）；
  - `UpdateStatus` 拒绝直接 `completed/refunded`。
- 非余额订单行为完全不变。

---

## 4. 充值 / 调账 / 退款 / 审计

### 4.1 管理员充值 / 调账（一期必做）

流程：

1. 管理员在 `UserManagePage` 打开“余额调整”弹窗，看到当前余额。
2. 选择方向（增加/扣减）、输入金额（元，前端转分）、填写原因（必填）。
3. 前端生成 `requestId`（`crypto.randomUUID()`），作为幂等键。
4. 后端 `POST /api/admin/users/:id/wallet/adjust`：
   - 权限：建议 `super_admin`；若允许 admin，则受单笔限额约束。
   - 校验：`amountCents > 0`、`<= balance_admin_adjust_limit_cents`、`reason` 非空、用户存在。
   - 事务：确保钱包行 → 条件 UPDATE（扣减时 `balance_cents >= amount`）→ 写流水 `type=admin_adjust`，`IdempotencyKey="admin_adjust:"+requestId` → 同事务写 `operation_logs`（操作人、前后余额、原因、IP）。
   - 返回最新余额与流水 ID。
5. 幂等：同一 `requestId` 重复提交 → 唯一索引冲突 → 查询已有流水，返回成功（不重复加减）。

### 4.2 用户充值（二期，复用 epay）

1. 新增 `recharge_orders`，单号 `TOP + UnixMilli + 12hex`（32 位，前缀区别于 `ORD`）。
2. `POST /api/user/wallet/recharge`：
   - 登录校验；`balance_recharge_enabled` 开启；
   - `amountCents` 在 `[min, max]` 内；
   - 创建 `pending` 充值单；
   - 复用 `generateEpaySign`，但 `notify_url` 必须指向新增的 `/api/payment/recharge/notify`，`return_url` 指向 `/api/payment/recharge/return`；
   - `name="余额充值"`，`money=FormatCents(amountCents)`；
   - 返回 `{payUrl, rechargeNo}`。
3. `HandleRechargeNotify`：
   - 复用 `VerifyNotify`（同一 `epay_key`）、`pid` 校验、`TRADE_SUCCESS`；
   - 按 `out_trade_no` 查 `recharge_orders`；金额必须等于 `amount_cents`；
   - 事务：`pending → processing` 抢占 → 钱包 `balance_cents + amount` → 写流水 `type=recharge`，`IdempotencyKey="recharge:"+rechargeNo` → `processing → completed`、`trade_no`、`pay_time`；
   - `trade_no` 唯一冲突 → 同充值单视为幂等，不同单返回错误；
   - 文本返回 `success/fail`。
4. 充值单查询：`GET /api/user/wallet/recharges?page=&size=`。
5. 充值 return：302 到 `/#/user?recharge=success|pending` 或 `/#/user/wallet?recharge=...`。
6. 安全：充值金额只信服务端订单快照；回调必须验签；`trade_no` 在 `orders` 与 `recharge_orders` 两张表都唯一，回调时先查订单再查充值单，若同一 `trade_no` 出现在两张表 → 拒绝并告警。

### 4.3 退款 / 撤销

一期建议支持**余额订单退款**（epay 退款不在本期范围，除非 gateway 提供退款 API）：

1. 仅 `completed` 且 `payment_method="balance"` 的订单。
2. 校验存在 `pay:<orderNo>` 流水；不存在 → 409（说明不是余额支付完成的）。
3. 幂等键 `refund:<orderNo>`；已存在退款流水 → 返回成功（不重复退款）。
4. 事务：钱包 `balance_cents + order_amount`（可加上限校验）→ 写流水 `type=refund`、`AmountCents=+amount`、`operator_type=admin` → 订单状态 `refunded`、`update_time`。
5. 卡密处理（产品决策）：
   - 默认**不自动停用**已发卡密（可能已被使用）；
   - 可选 `disableCards=true`：在同一事务中把该订单的卡密 `status` 置为停用（`2`），并记录操作日志；
   - 若卡密已被使用，退款前弹窗提示管理员。
6. 撤销/失败：余额订单不会出现“已扣款但未完成”的中间态（事务原子），因此不需要补偿任务；若历史数据异常，提供管理端“按订单补退款”工具（仍走同一幂等键）。

### 4.4 权限与金额上下限（建议默认值，需产品确认）

| 项 | 建议默认 | 配置键 |
|---|---|---|
| 余额功能总开关 | `false` | `balance_enabled` |
| 允许余额支付订单 | `false` | `balance_pay_enabled` |
| 允许用户在线充值 | `false` | `balance_recharge_enabled` |
| 单笔充值最小 | ¥1（100 分） | `balance_recharge_min_cents` |
| 单笔充值最大 | ¥5,000（500,000 分） | `balance_recharge_max_cents` |
| 管理员单笔调账上限 | ¥100,000（10,000,000 分） | `balance_admin_adjust_limit_cents` |
| 单用户余额上限 | ¥1,000,000（100,000,000 分） | `balance_max_cents`（可 0=不限） |
| 单笔余额支付上限 | 0=不限（或 ¥100,000） | `balance_max_pay_cents` |
| 退款开关 | `true` | `balance_refund_enabled` |
| 调账/退款权限 | `super_admin`（建议） | 代码内 `RequireRole` |

权限矩阵建议：

| 操作 | admin | super_admin |
|---|---|---|
| 查看用户余额/流水 | ✅ | ✅ |
| 管理员调账 | ⚠️ 受单笔限额（可选） | ✅ |
| 余额订单退款 | ❌（建议） | ✅ |
| 修改余额设置 | ❌ | ✅（或沿用 settings 权限） |

### 4.5 审计日志

- `wallet_transactions`：资金事实账，**只插入、不更新、不删除**（退款/撤销用新流水，不修改旧行）。
- `operation_logs`（现有 `AuditService.Log` / `handler.audit`）：
  - `wallet.adjust`：操作人、目标用户、方向、金额、调整前后余额、原因、requestId、IP；
  - `wallet.refund`：订单号、退款金额、是否停用卡密、原因；
  - `wallet.recharge.manual`（如线下充值）；
  - `settings.save` 已覆盖余额设置变更（敏感键审计）。
- 日志中不记录任何密钥；金额用分记录，展示层转元。
- 对账任务：定期执行“钱包余额 vs 流水 SUM”，不一致写入告警日志/管理端提示。

---

## 5. API 契约

统一响应沿用现有 `Success/Fail`：`{success, message, data}`；错误用 HTTP 状态码 + `message`（现有风格，不新增业务码字段，避免前端大改）。

### 5.1 新增用户端接口

| 方法/路径 | 认证 | 请求 | 成功响应 | 主要错误 |
|---|---|---|---|---|
| `GET /api/user/wallet` | 用户 | 无 | `{success,data:{userId,balanceCents,balance,currency:"CNY",updatedAt}}` | 401 |
| `GET /api/user/wallet/transactions?page=1&size=20&type=` | 用户 | query | `{success,data:{items:[{id,type,amountCents,amount,balanceAfterCents,balanceAfter,bizType,bizNo,remark,createTime}],total,page,size}}` | 401 |
| `POST /api/payment/balance` | 用户 | `{orderNo}` | `{success,message:"支付成功",data:{order,balanceCents,balance}}` | 400 余额不足/金额无效；401；403 非本人；404；409 状态冲突/已支付 |
| `POST /api/user/wallet/recharge`（二期） | 用户 | `{amountCents,paymentMethod}` | `{success,payUrl,data:{rechargeNo}}` | 400 金额不在范围；403 未开启；429 |
| `GET /api/user/wallet/recharges?page=&size=`（二期） | 用户 | query | `{success,data:{items,total,page,size}}` | 401 |

说明：

- `POST /api/payment/balance` 放在 payment 路由组，语义与 `PaymentPay` 对齐；请求体只接受 `orderNo`，**绝不接受客户端金额**。
- `data.order` 直接返回现有 `model.Order`（含 `order_id`、`total_price`、`card_keys`、`payTime` 等），前端沿用现有字段映射。
- 余额不足返回 400，`message="余额不足"`，可选在 `data` 中带 `{requiredCents, availableCents}`（加法，不影响旧前端）。

### 5.2 新增管理端接口

| 方法/路径 | 权限 | 请求 | 成功响应 | 主要错误 |
|---|---|---|---|---|
| `GET /api/admin/users/:id/wallet` | admin/super_admin | 无 | `{success,data:{userId,balanceCents,balance,updatedAt}}` | 401/403/404 |
| `GET /api/admin/users/:id/wallet/transactions?page=&size=&type=` | admin/super_admin | query | 分页流水 | 401/403/404 |
| `POST /api/admin/users/:id/wallet/adjust` | super_admin（建议） | `{amountCents,direction:"credit"\|"debit",reason,requestId}` | `{success,message,data:{balanceCents,balance,transactionId}}` | 400 金额/原因/限额；403；404；409 幂等冲突 |
| `GET /api/admin/wallet/transactions?userId=&type=&startTime=&endTime=&page=&size=` | admin/super_admin | query | 全站流水分页 | 401/403 |
| `POST /api/admin/orders/:orderNo/refund` | super_admin（建议） | `{reason,requestId,disableCards:false}` | `{success,message,data:{order,refundedCents,balanceCents,balance}}` | 400 非余额订单；403；404；409 已退款/状态不允许 |
| `GET /api/admin/wallets/reconciliation`（可选） | super_admin | 无 | 不一致列表 | 401/403 |

### 5.3 修改的现有接口

| 接口 | 变更 | 兼容性 |
|---|---|---|
| `POST /api/orders` | `paymentMethod` 接受 `"balance"`；余额订单不返回 `paymentUrl`；`data` 结构不变 | 纯加法；旧前端只发 alipay/wxpay/qqpay 时行为不变 |
| `GET /api/settings/all`（匿名） | `Public()` 白名单新增 `balance_enabled`、`balance_pay_enabled`、`balance_recharge_enabled`、`balance_recharge_min_cents`、`balance_recharge_max_cents` | 纯加法；不暴露管理员限额 |
| `POST /api/settings/save` | `settingsSchema` 新增余额键；保存时校验类型/范围 | 旧键行为不变；新增键必须同步 schema |
| `POST /api/payment/pay` | 拒绝 `paymentMethod=="balance"` 或 `order.payment_method=="balance"` | 旧 epay 订单不受影响 |
| `POST /api/orders/admin/updateStatus` | 余额订单禁止直接 `completed/refunded` | 旧订单不受影响 |
| `GET /api/auth/user/info`（可选） | 可增加 `balanceCents/balance` | 建议不改，前端单独调 `/user/wallet`，减少 auth DTO 耦合 |
| `GET /api/admin/users`（可选） | 可批量附带余额，避免前端 N+1 | 建议先不做，管理端按需查询 |

### 5.4 错误文案约定

| 场景 | HTTP | message |
|---|---|---|
| 未登录 | 401 | 请先登录 |
| 非本人订单 | 403 | 无权操作此订单 |
| 余额支付未开启 | 403/400 | 余额支付未开启 |
| 订单不存在 | 404 | 订单不存在 |
| 订单状态不允许支付 | 409 | 订单状态不允许支付 |
| 并发抢占失败 | 409 | 订单已被其他请求处理 |
| 重复支付（非幂等路径） | 409 | 订单已支付，请勿重复提交 |
| 已通过其他方式支付 | 409 | 订单已通过其他方式支付 |
| 余额不足 | 400 | 余额不足 |
| 金额无效 | 400 | 订单金额无效 / 调整金额必须大于 0 |
| 超出限额 | 400 | 超出单笔限额 |
| 退款非余额订单 | 400 | 仅支持余额支付订单退款 |
| 已退款 | 409 | 退款已处理，请勿重复提交 |

---

## 6. 前端改造

### 6.1 `src/services/api.js`

新增：

```js
export const walletApi = {
  getWallet() { return apiRequest('/user/wallet') },
  getTransactions(params = {}) {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => { if (v !== '' && v != null) q.append(k, v) })
    return apiRequest(`/user/wallet/transactions?${q.toString()}`)
  },
  payWithBalance(orderNo) {
    return apiRequest('/payment/balance', { method: 'POST', body: JSON.stringify({ orderNo }) })
  },
  recharge(data) {
    return apiRequest('/user/wallet/recharge', { method: 'POST', body: JSON.stringify(data) })
  },
  getRecharges(params = {}) { /* 分页 query */ }
}

export const adminWalletApi = {
  getUserWallet(userId) { return apiRequest(`/admin/users/${userId}/wallet`) },
  getUserTransactions(userId, params = {}) { /* ... */ },
  adjust(userId, data) { return apiRequest(`/admin/users/${userId}/wallet/adjust`, { method: 'POST', body: JSON.stringify(data) }) },
  listTransactions(params = {}) { /* /admin/wallet/transactions */ },
  refundOrder(orderNo, data) { return apiRequest(`/admin/orders/${orderNo}/refund`, { method: 'POST', body: JSON.stringify(data) }) }
}
```

并加入默认导出对象。

### 6.2 `src/components/UserPage.vue`

**状态**

```js
const wallet = reactive({ balanceCents: 0, balance: '0.00', currency: 'CNY', loaded: false })
const walletLoading = ref(false)
const walletTransactions = ref([])
const walletTxTotal = ref(0)
const walletTxPage = ref(1)
const rechargeDialogVisible = ref(false)
const rechargeForm = reactive({ amountCents: 1000, paymentMethod: 'alipay' })
const publicSettings = reactive({ balanceEnabled: false, balancePayEnabled: false,
  rechargeEnabled: false, rechargeMinCents: 100, rechargeMaxCents: 500000 })
```

**方法**

- `fetchWallet()`：`walletApi.getWallet()`，失败时 `loaded=false`，余额支付选项置灰。
- `fetchWalletTransactions()`：分页加载，类型文案映射 `payment=消费 / refund=退款 / recharge=充值 / admin_adjust=管理员调整`，金额正负颜色。
- `fetchPublicBalanceSettings()`：从 `settingsApi.getAllSettings()`（匿名返回 Public 白名单）读取开关与限额；失败则默认全部关闭。
- `purchaseCard()` 改造：
  1. 保留确认框；若选择余额，确认框增加“当前余额 ¥x，支付后余额 ¥y”。
  2. `createOrderData.paymentMethod = paymentMethod.value`（包含 `balance`）。
  3. 调 `orderApi.createOrder` 得到订单号。
  4. 若 `paymentMethod.value === 'balance'`：
     - `const payRes = await walletApi.payWithBalance(order.order_id)`
     - 成功：`ElMessageBox.alert` 展示订单号/金额/卡密（若返回 `card_keys`），刷新 `fetchWallet()`、`fetchOrders()`；
     - 失败（余额不足）：提示并提供“去充值”按钮；订单保持 pending，可在购买记录里重试；
     - 失败（409 已支付）：刷新订单与余额，按成功处理。
  5. 非余额：沿用 `result.paymentUrl` 跳转 + 轮询。
- `onMounted`：并行 `fetchWallet()`、`fetchPublicBalanceSettings()`；解析 `?payment=success` 与（二期）`?recharge=success` 后刷新。

**模板**

- 侧边菜单新增 `wallet`：“我的钱包”（位于“购买卡密”之后）。
- 顶部/仪表盘增加余额卡片：`余额 ¥{{ wallet.balance }}` + “充值”按钮（未开启充值时显示“联系管理员充值”）。
- 两张购买卡的支付方式 radio 增加：
  ```html
  <el-radio label="balance" :disabled="!canUseBalance">
    余额支付（¥{{ wallet.balance }}）
  </el-radio>
  <div v-if="!canUseBalance" class="balance-hint">
    余额不足，<el-link @click="activeMenu='wallet'">去充值</el-link>
  </div>
  ```
  `canUseBalance = publicSettings.balancePayEnabled && wallet.loaded && wallet.balanceCents >= totalCents`。
- 购买记录表增加“支付”按钮（`pending` 且 `paymentMethod==='balance'`）→ 重新调用余额支付；增加支付方式列（`balance` 显示“余额支付”）。
- 钱包 section：余额大卡片、充值按钮、流水表格（时间/类型/金额/余额/备注）、分页、空状态。
- 充值弹窗：预设 ¥10/¥30/¥50/¥100/自定义；金额输入以元展示、提交转分；校验 min/max；提交后 `window.location.href = payUrl`。

**状态与边界**

- 未登录：沿用现有 401 刷新逻辑；余额入口点击跳登录。
- 钱包加载失败：显示 `--`，禁用余额支付，避免误判余额充足。
- 双击/重复提交：按钮 `loading` + 后端幂等；余额支付失败后先刷新再重试。
- 订单创建成功但余额支付网络超时：提示“订单已创建，请到购买记录重试支付”，不自动再次 `createOrder`（避免重复订单）。

### 6.3 `src/components/UserSettingsPage.vue`（可选）

- 在“系统设置”上方增加“账户余额”卡片：余额 + “查看钱包/充值”按钮（通过 emit 或路由到 UserPage 的 wallet section）。
- 若不想跨组件跳转，可仅在 `UserPage` 的个人信息页增加余额卡片；二选一，建议放 `UserPage`。

### 6.4 `src/components/SettingsPage.vue`

新增“余额设置”section（建议 id `settings-balance`）：

- `balance_enabled`：启用余额账户
- `balance_pay_enabled`：允许余额支付订单
- `balance_recharge_enabled`：允许用户在线充值（复用易支付）
- `balance_recharge_min_cents` / `balance_recharge_max_cents`：以元输入、提交转分
- `balance_refund_enabled`：允许余额订单退款
- `balance_admin_adjust_limit_cents`：管理员单笔调账上限（元）
- `balance_max_cents`：单用户余额上限（元，0=不限）

注意事项：

- `SettingsPage` 保存时发送整个 `settings` 对象；必须把新键加入 reactive 默认值和表单，且 `settingsSchema` 同步，否则 `SaveSettings` 会因“不支持的设置项”整次失败。
- 前端校验 `min <= max`；后端也做同样校验（仅当两个键同时提交时）。
- 在 `NavigationBar.vue` 的 settings 子菜单增加“余额设置”（`handleSubMenuClick('settings','balance')`），`SettingsPage` 支持对应锚点/滚动。

### 6.5 `src/components/OrdersManagePage.vue`

- 支付方式列增加映射：`balance → 余额支付`，并用 `el-tag` 区分。
- `pending` 的余额订单：不显示 epay“支付”相关操作；“完成”按钮改为提示“余额订单请让用户使用余额支付”，或仅保留“失败/取消”。
- `completed` 的余额订单：增加“退款到余额”按钮（仅 `super_admin` 可见），弹窗填写原因、可选“停用该订单卡密”，调用 `adminWalletApi.refundOrder`。
- 退款成功后刷新列表与统计；状态 `refunded` 已有展示样式。
- 详情弹窗增加 `trade_no`/流水号（可选）。

### 6.6 `src/components/UserManagePage.vue`

- 用户卡片增加“余额 ¥x.xx”展示（打开页面时按需批量/单个查询；建议先只在该用户操作弹窗中查询，避免列表 N+1）。
- 增加“余额调整”按钮（`super_admin` 可见）：
  - 弹窗展示当前余额、方向（增加/扣减）、金额（元）、原因、调整后余额预览；
  - 前端生成 `requestId = crypto.randomUUID()`（提交时生成，失败重试沿用同一个）；
  - 调 `adminWalletApi.adjust`；
  - 成功后刷新余额并提示。
- 增加“流水”抽屉/弹窗：分页表格（时间/类型/金额/余额/原因/操作人）。
- 用户删除：若余额 > 0，前端提示“请先处理余额”；后端也应拒绝删除（见 7.4）。

### 6.7 `src/components/PricingManagePage.vue`（可选）

- 若产品要求“仅部分规格支持余额支付”，在 `card_pricing` 增加 `balance_enabled` 字段和表格开关；否则不做，使用全局开关即可（推荐全局，减少改动）。

### 6.8 `src/components/NavigationBar.vue` / `Dashboard.vue`

- 管理端 settings 子菜单新增“余额设置”。
- 如需“钱包流水”独立管理页，可在 `Dashboard.vue` 增加 tab 并复用 `adminWalletApi.listTransactions`；一期可先放在用户管理页内，减少新页面。

### 6.9 `src/data/mockData.js`

- 更新 mock 定价/订单数据，补充 `balance` 支付方式与余额字段，避免开发环境（后端不可用）演示时布局缺项。

---

## 7. 兼容与迁移

### 7.1 设置与开关

新增 settings 键（默认值全部关闭）：

| 键 | 默认 | 说明 |
|---|---|---|
| `balance_enabled` | `false` | 余额功能总开关（前端展示） |
| `balance_pay_enabled` | `false` | 允许余额支付 |
| `balance_recharge_enabled` | `false` | 允许用户 epay 充值 |
| `balance_recharge_min_cents` | `100` | 单笔充值下限（分） |
| `balance_recharge_max_cents` | `500000` | 单笔充值上限（分） |
| `balance_refund_enabled` | `true` | 允许余额退款 |
| `balance_admin_adjust_limit_cents` | `10000000` | 管理员单笔调账上限（分） |
| `balance_max_cents` | `100000000` | 单用户余额上限（分，0=不限） |
| `balance_max_pay_cents` | `0` | 单笔余额支付上限（分，0=不限） |

运行时判断：

```go
func (p *PaymentService) BalanceEnabled() bool {
    s := &SettingsService{Core: p.Core}
    return s.Bool("balance_enabled", false)
}
func (p *PaymentService) BalancePayEnabled() bool {
    s := &SettingsService{Core: p.Core}
    return s.Bool("balance_enabled", false) && s.Bool("balance_pay_enabled", false)
}
func (p *PaymentService) BalanceRechargeEnabled() bool {
    s := &SettingsService{Core: p.Core}
    return s.Bool("balance_enabled", false) && s.Bool("balance_recharge_enabled", false)
}
```

### 7.2 旧订单 / 旧用户 / epay 并存

- 旧订单：没有 `payment_method="balance"`，全部走原逻辑；`UpdateStatus` 守卫只对余额订单生效。
- 旧用户：无钱包行；`GET /user/wallet`、支付、调账时懒创建 0 余额行；管理员列表不强制 join。
- epay：完全保留；`payment_enabled` 继续只控制 epay。余额支付独立开关，允许“epay 关闭、余额开启”的组合。
- `POST /api/orders` 的非管理员在线下单判断改为：
  ```go
  onlineEnabled := epayEnabled || balancePayEnabled
  if !onlineEnabled && !isAdmin { 403 "支付功能未开启，暂不支持在线下单" }
  ```
- 管理员免支付发卡：仅当 `!epayEnabled && !balancePayEnabled`，避免余额开启后管理员下单被免费发卡。
- `PaymentPay` 只服务 epay 订单；余额订单返回明确错误，防止用户误走 epay 重复支付。

### 7.3 数据库迁移顺序

1. **备份数据库**（生产 MySQL 先 `mysqldump`；SQLite 复制 `data/kami.db`）。
2. 发布后端（新模型 + `allModels()` + settings 默认值 + schema）：启动时 `AutoMigrate` 创建 `user_wallets`、`wallet_transactions`、`recharge_orders`；`Seed` 只插入缺失 settings，不改旧值。
3. 可选执行存量用户回填 SQL（懒创建也可，不阻塞）。
4. 管理员在设置页确认余额开关与限额（默认关闭）。
5. 发布前端（未开启时入口隐藏；开启后展示）。
6. 小范围验证：管理员给测试用户调账 → 用户余额支付 → 订单/卡密/流水核对 → 管理员退款 → 余额恢复。
7. 再开启 `balance_pay_enabled`；最后视需要开启 `balance_recharge_enabled`。

### 7.4 回滚方案

- **功能回滚（推荐）**：关闭 `balance_pay_enabled` / `balance_recharge_enabled`；前端隐藏入口；epay 与旧订单不受影响。已产生的余额订单/流水保留，退款可由管理员继续处理。
- **代码回滚**：旧代码不识别新表/新设置，不会读写它们；新表保留无副作用。回滚前应确认无待处理余额订单（pending 余额订单可由管理员改为 `failed/cancelled` 或保留待新版本恢复）。
- **数据回滚**：不建议删表；确需清理时先导出 `wallet_transactions` 与 `user_wallets` 备份，再按用户维度核对。
- **用户删除策略**：现有 `DeleteUser`（`service/user.go:254`）是硬删除。新增逻辑：
  - 余额 > 0 → 拒绝删除（提示先退款/调账）；
  - 余额 = 0 → 允许删除，但保留 `wallet_transactions`（无外键）作为审计记录；建议将 `operator`/`user_id` 保留，不级联删除流水。
- **多租户**：`user_wallets.tenant_id` 预留给未来隔离；一期按 `user_id` 全局唯一，不做租户拆分（需产品确认）。

---

## 8. 安全与测试

### 8.1 安全要点

| 风险 | 措施 |
|---|---|
| 越权支付他人订单 | `userID` 只从 Bearer token 取；`order.UserID != userID` → 403；忽略 body 中的 userId/user_id |
| 金额篡改 | 支付金额只取服务端 `order.TotalPrice`；下单价格只信 `card_pricing`；不接受客户端金额 |
| 负数/溢出 | `amountCents > 0`；条件 UPDATE `balance_cents >= amount`；配置上限；int64 范围校验 |
| 并发双花 | 钱包行条件 UPDATE + 订单状态抢占 + 唯一幂等流水，三者同一事务 |
| 重复请求/重放 | `pay:<orderNo>`、`refund:<orderNo>`、`recharge:<rechargeNo>`、`admin_adjust:<requestId>` 唯一索引 |
| 管理员绕过扣款 | 余额订单禁止走 `CompleteOrderWithTradeNo` / `UpdateStatus("completed")` / `PaymentPay` |
| 退款滥用 | 仅 `completed` 余额订单；仅 `super_admin`；幂等；原因必填；审计 |
| 充值回调伪造 | 复用 epay MD5 验签 + `pid` 校验 + 金额校验 + `trade_no` 唯一 |
| 设置被篡改 | `settingsSchema` 白名单 + 类型/范围校验 + 敏感操作审计 |
| 日志泄露 | 不记录密钥；金额/订单号可记录；操作日志含 IP/操作人 |
| SQL 注入 | GORM 参数化；禁止拼接 SQL |
| XSS | Vue 默认转义；备注字段展示需转义 |
| 速率限制 | `/payment/balance`、`/user/wallet/recharge`、`/admin/.../adjust` 加 `RateLimit`（建议 30/min、10/min、30/min） |
| 禁用用户 | 支付前校验 `users.status == 1`；禁用用户不能发起余额支付/充值 |
| 删除用户 | 余额 > 0 拒绝删除；流水保留 |
| 对账 | 定期核对 `user_wallets.balance_cents` 与流水 SUM；异常告警 |

### 8.2 测试清单

**Service 单元测试（新增 `backend-go/internal/service/wallet_test.go`）**

1. `YuanToCents` 舍入：0.01 / 0.02 / 35.00 / 168.99 / 0.005（按 `math.Round` 规则）。
2. 钱包懒创建：并发 20 个 goroutine 同时 `Get`，只产生一行；`user_id` 唯一。
3. 余额支付成功：余额减少、`pay:` 流水一条、订单 `completed`、`card_keys` 非空、卡密数量/规格正确。
4. 余额不足：返回 400，余额不变、无流水、订单仍 `pending`。
5. 并发同一订单：2 个 goroutine，恰好一个成功；另一个 409 或幂等成功；余额只扣一次。
6. 并发不同订单（余额只够一笔）：只有一笔成功；余额 ≥ 0。
7. 支付重试：成功后再次调用 → 幂等成功，无新流水、无二次扣款。
8. 发卡失败：构造无效卡规格/强制错误 → 事务回滚，余额恢复、订单 `pending`、无流水。
9. epay 先完成：余额支付返回 409/幂等；余额不变。
10. 管理员完成余额订单被拒：`CompleteOrderWithTradeNo` / `UpdateStatus("completed")` 返回 409。
11. 退款：余额恢复、`refund:` 流水一条、订单 `refunded`；重复退款幂等。
12. 管理员调账：credit/debit 正确；debit 余额不足拒绝；超限拒绝；`requestId` 幂等；审计日志写入。
13. 充值（二期）：通知验签失败/金额不符/重复通知/`trade_no` 冲突；成功入账与幂等。
14. 对账 SQL：构造不一致数据，检测出差异。

**Handler 集成测试（复用 `backend-go/internal/handler/integration_test.go` 的 `newTestApp`）**

1. 未登录访问 `/user/wallet`、`/payment/balance` → 401。
2. 用户 A 支付用户 B 的订单 → 403。
3. 余额支付未开启 → 400/403。
4. `POST /orders` 在 epay 关闭、余额开启时成功创建 `payment_method=balance`，且无 `paymentUrl`。
5. 余额支付成功响应结构；重复请求幂等。
6. 管理员调账：admin 拒绝（若仅 super_admin）、super_admin 成功、审计日志存在。
7. 退款接口：非余额订单 400、重复退款 409/幂等、成功余额入账。
8. 设置保存：新键通过 schema；非法/未知键被拒；公开 settings 包含余额开关。
9. `PaymentPay` 对余额订单返回 400。
10. 用户删除时余额 > 0 被拒。

**前端验证（手工/E2E）**

1. 开关关闭：购买页无余额选项、无钱包入口；epay 流程与现在一致。
2. 开关开启：余额展示、余额支付选项、余额不足禁用与“去充值”提示。
3. 支付成功：订单完成、卡密展示、余额减少、流水新增。
4. 支付失败：订单保持 pending、余额不变、可从购买记录重试。
5. 钱包页：分页、类型文案、金额颜色、空状态、移动端布局。
6. 管理员调账：金额校验、方向、原因、余额预览、幂等重试。
7. 管理员退款：按钮权限、原因必填、重复退款提示、余额恢复。
8. 设置页：新 section 保存成功、刷新后保持、非法值被后端拒绝。
9. 回归：epay 下单/回调/return、订单管理、用户管理、定价管理。

---

## 9. 实施拆分（阶段 / 文件 / 工作量 / 依赖 / 验收）

> 工作量为单人开发估算，含自测，不含产品评审与联调等待；前端与后端可部分并行。

| 阶段 | 任务 | 涉及文件 | 预估 | 依赖 | 验收标准 |
|---|---|---|---|---|---|
| P0 产品决策 | 确认第 10 节问题；冻结 settings 键名/API 路径/权限 | 本文档 | 0.5d | — | 决策记录签字；接口路径不再变 |
| P1 数据层 | 新增 3 个模型；`allModels()`；seed 默认设置；wallet service（GetOrCreate/换算/流水分页）；settings schema + Public 白名单 | `internal/model/models.go`、`dto.go`、`internal/store/store.go`、`internal/service/wallet.go`（新）、`internal/service/settings_validate.go`、`internal/service/core.go`、`databaes/*.sql` | 1.5-2d | P0 | 新库 AutoMigrate 成功；旧库升级成功；单测通过 |
| P2 余额支付 | 下单开关/默认支付方式；`PayOrderWithBalance` 原子事务；`CompleteOrderWithTradeNo` 守卫；`UpdateStatus` 守卫；`PaymentPay` 守卫；handler + 路由；单测/集成测试 | `internal/service/order.go`、`internal/service/payment.go`、`internal/handler/system.go`、`internal/handler/orders.go`、`internal/handler/handler.go`、`internal/service/order_test.go`、`internal/service/wallet_test.go` | 2-3d | P1 | 余额支付成功/失败/并发/幂等测试全绿；epay 回归通过 |
| P3 管理端资金操作 | 管理员查看余额/流水、调账、退款、审计；RBAC；handler + 路由 + 测试 | `internal/service/wallet.go`、`internal/handler/admin.go`、`internal/handler/wallet.go`（新）、`internal/handler/handler.go` | 1.5-2d | P1/P2 | 调账/退款幂等；权限正确；审计可查 |
| P4 用户前端 | `api.js`；`UserPage` 钱包/余额支付/购买记录重试/充值入口；`SettingsPage` 余额设置；`NavigationBar`；`OrdersManagePage` 支付方式/退款；`UserManagePage` 调账/流水 | `src/services/api.js`、`src/components/UserPage.vue`、`SettingsPage.vue`、`NavigationBar.vue`、`OrdersManagePage.vue`、`UserManagePage.vue`、`src/data/mockData.js` | 2-3d | P2/P3（接口可用） | 手工/E2E 清单通过；开关关闭时零变化 |
| P5 用户充值（二期） | `recharge_orders`；`CreateRechargePaymentURL`；recharge notify/return；充值查询；前端充值弹窗/记录 | `internal/service/payment.go`、`internal/handler/system.go`、`internal/handler/wallet.go`、`internal/model/models.go`、`src/components/UserPage.vue`、`src/services/api.js` | 1.5-2d | P2/P4 + 产品确认 | 充值回调幂等、金额校验、到账准确 |
| P6 加固与上线 | 并发压测/对账脚本；SQLite busy_timeout/重试；MySQL 5.6/8 迁移演练；文档；灰度/回滚演练 | `internal/store/store.go`、`internal/service/wallet.go`、README/deployment | 1d | P2-P5 | 对账一致；压测无负余额；回滚演练通过 |

**关键依赖顺序**

```
P0 → P1 → P2 → P3 → P4
              └────→ P5（可与 P4 后半并行）
P2/P3/P4/P5 → P6
```

**建议里程碑**

- M1（P1+P2）：后端可用余额支付，接口测试通过（前端未接入）。
- M2（P3+P4）：用户可自助余额支付，管理员可调账/退款。
- M3（P5）：用户可 epay 充值。
- M4（P6）：生产灰度与全量。

---

## 10. 必须确认的产品决策

> 以下问题不确认会直接影响数据模型/API/权限，建议在 P0 一次性拍板。

1. **余额资金来源**：一期是否只允许管理员调账？还是必须同时支持用户 epay 充值？（推荐：一期调账+支付，二期充值）
2. **退款策略**：谁有权退款（admin/super_admin）？退款是否自动停用该订单卡密？卡密已被使用是否仍可退？
3. **支付方式切换**：订单创建后是否允许从 epay 改为余额（或反向）？（推荐：不允许，按订单创建时的方式支付；失败可重新下单）
4. **管理员强制完成余额订单**：是否允许“线下已收款，管理员强制完成”？若允许，是否扣余额/写哪种流水？（推荐：默认禁止，仅保留显式“线下收款”操作并审计）
5. **权限**：调账/退款是否仅 `super_admin`？admin 是否可查看全部用户余额/流水？
6. **限额**：单笔充值 min/max、单笔调账上限、单用户余额上限、单笔余额支付上限分别是多少？
7. **负余额/透支**：是否允许？（推荐：不允许）
8. **提现/兑回**：是否需要余额提现？（推荐：不做，合规与风控成本高）
9. **多租户**：余额是否按租户隔离？管理员是否只能看本租户用户？（现有 `tenant_id` 已存在）
10. **定价维度**：余额支付是全局开关，还是每个 `card_pricing` 单独开关？（推荐：全局）
11. **pending 订单过期**：现有系统不过期；余额订单是否需要超时关闭？（余额支付不预冻结，过期非必需）
12. **删除用户**：余额 > 0 是否禁止删除？流水保留多久？
13. **通知**：余额支付成功是否发送邮件/站内通知？现有仅下单邮件。
14. **币种/精度**：是否只支持 CNY、两位小数？（推荐：是，整数分）
15. **对账与告警**：是否接受“每日对账任务 + 管理端不一致列表”，还是必须实时强一致校验？

---

## 11. 风险清单与缓解

| 风险 | 影响 | 缓解 |
|---|---|---|
| 管理员“完成”按钮绕过扣款 | 免费发卡/资金损失 | `CompleteOrderWithTradeNo` + `UpdateStatus` 双重守卫；余额订单只能走专用事务 |
| 并发双花 | 余额变负/多扣 | 条件 UPDATE + 订单抢占 + 唯一流水，同一事务；并发测试 |
| 发卡失败导致钱卡两空 | 用户投诉/对账失败 | 扣款与发卡同事务；失败全回滚；重试幂等 |
| float 精度 | 1 分钱误差/对账不平 | 全链路整数分；边界只换算一次；价格表两位小数 |
| SQLite 写锁 | `database is locked` | 配置 busy_timeout（如 5000ms）；对 `SQLITE_BUSY` 做有限重试；生产用 MySQL |
| MySQL 5.6 兼容 | DDL/索引失败 | 避免 CHECK/表达式默认；索引名 <64 字符；先在生产同版本演练 |
| 设置保存整包失败 | 新键未加 schema 导致设置页无法保存 | schema/seed/前端三处同步；集成测试覆盖 |
| 旧前端/旧客户端 | 传入未知 paymentMethod 或旧字段 | 后端默认/校验；响应只做加法；开关关闭时入口隐藏 |
| 充值回调与订单回调混用 | 串单/重复入账 | 独立 `recharge_orders` + 独立 notify URL + `trade_no` 唯一 + 金额校验 |
| 退款重复/越权 | 资金损失 | 幂等键 + 权限 + 状态校验 + 审计 |
| 用户删除导致流水孤儿 | 审计缺失 | 余额>0 拒绝删除；流水保留；不做级联删除 |
| 余额支付接口被刷 | 资源消耗/探测余额 | RateLimit + 登录校验 + 归属校验 |
| 前端误显示余额充足 | 支付失败体验差 | 钱包加载失败禁用选项；支付前服务端再次校验；失败提示去充值 |
| 订单重复创建（网络重试） | 多笔 pending 订单 | 按钮 loading；失败后刷新订单而非自动重试创建；后续可加 `clientRequestId` 幂等 |

---

## 12. 附录：关键代码骨架（实施参考，非最终代码）

### 12.1 支付开关

```go
// backend-go/internal/service/payment.go
func (p *PaymentService) BalanceEnabled() bool {
	s := &SettingsService{Core: p.Core}
	return s.Bool("balance_enabled", false)
}

func (p *PaymentService) BalancePayEnabled() bool {
	s := &SettingsService{Core: p.Core}
	return s.Bool("balance_enabled", false) && s.Bool("balance_pay_enabled", false)
}

func (p *PaymentService) BalanceRechargeEnabled() bool {
	s := &SettingsService{Core: p.Core}
	return s.Bool("balance_enabled", false) && s.Bool("balance_recharge_enabled", false)
}
```

### 12.2 下单开关（order.go）

```go
epayEnabled := NewPaymentService(s.Core).IsEnabled()
balanceEnabled := NewPaymentService(s.Core).BalancePayEnabled()
isBalance := req.PaymentMethod == "balance"

if isBalance && !balanceEnabled {
	return nil, NewAppError(400, "余额支付未开启")
}
if !epayEnabled && !balanceEnabled && !isAdmin {
	return nil, NewAppError(403, "支付功能未开启，暂不支持在线下单")
}
// 默认支付方式：epay 开→wechat；仅余额开→balance；都关→wechat（管理员免支付路径）
// 管理员免支付发卡仅在 !epayEnabled && !balanceEnabled 时执行
```

### 12.3 余额支付核心（order.go，伪代码）

```go
func (s *OrderService) PayOrderWithBalance(userID uint, orderNo string) (*model.Order, *model.UserWallet, error) {
	now := time.Now()
	var order model.Order
	var wallet model.UserWallet

	err := s.Core.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("order_no = ?", orderNo).First(&order).Error; err != nil {
			return NewAppError(404, "订单不存在")
		}
		if order.UserID != userID {
			return NewAppError(403, "无权操作此订单")
		}
		if order.Status == "completed" {
			var count int64
			tx.Model(&model.WalletTransaction{}).
				Where("idempotency_key = ?", "pay:"+orderNo).Count(&count)
			if count > 0 {
				return tx.Where("user_id = ?", userID).First(&wallet).Error
			}
			return NewAppError(409, "订单已通过其他方式支付")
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

		amountCents := YuanToCents(order.TotalPrice)
		if amountCents <= 0 {
			return NewAppError(400, "订单金额无效")
		}

		// 确保钱包行存在
		w := model.UserWallet{UserID: userID, BalanceCents: 0, CreateTime: &now, UpdateTime: &now}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&w).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).First(&wallet).Error; err != nil {
			return err
		}

		// 抢占订单
		res := tx.Model(&model.Order{}).
			Where("order_no = ? AND status = ?", orderNo, "pending").
			Updates(map[string]any{"status": "processing", "update_time": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return NewAppError(409, "订单已被其他请求处理")
		}

		// 条件扣款（防负数/防并发）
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
			UserID: userID, Type: "payment", AmountCents: -amountCents,
			BalanceAfterCents: wallet.BalanceCents, BizType: "order", BizNo: order.OrderNo,
			IdempotencyKey: "pay:" + order.OrderNo,
			OperatorType: "user", OperatorID: userID, OperatorName: order.Username,
			CreateTime: now,
		}
		if err := tx.Create(&ledger).Error; err != nil {
			if isDuplicateKeyError(err) {
				return NewAppError(409, "订单已支付，请勿重复提交")
			}
			return err
		}

		cardReq := model.CreateCardsRequest{
			Count: order.Quantity, CardType: order.CardType,
			Duration: order.Duration, TotalCount: order.TotalCount,
			VerifyMethod: "web", EncryptionType: "advanced",
			AllowReverify: 1, OrderNo: order.OrderNo,
		}
		cards, err := NewCardService(s.Core).CreateCardsInTx(tx, cardReq, "user", order.UserID, order.Username)
		if err != nil {
			return err
		}
		keys := make([]string, len(cards))
		for i, c := range cards {
			keys[i] = c.CardKey
		}
		cardKeys := strings.Join(keys, ",")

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
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	// 事务提交后再发通知/钩子
	NewCardService(s.Core).notifyCardsCreated(cards, cardReq, order.Username)
	s.Core.Hooks.Dispatch("order.completed", map[string]any{
		"orderNo": order.OrderNo, "userId": order.UserID, "amount": order.TotalPrice,
	})
	s.Core.Chain.Append(fmt.Sprintf("order.completed no=%s user=%d amount=%.2f method=balance", order.OrderNo, order.UserID, order.TotalPrice))
	return &order, &wallet, nil
}
```

> 实现注意：`cards/cardKeys/cardReq` 变量需在事务闭包外声明，避免作用域问题；`wallet` 在读回后要返回给 handler。

### 12.4 管理员调账骨架

```go
func (s *WalletService) Adjust(adminID uint, adminName string, userID uint, amountCents int64,
	direction, reason, requestID string, ip string) (*model.UserWallet, error) {
	if amountCents <= 0 {
		return nil, NewAppError(400, "调整金额必须大于 0")
	}
	// 校验限额、原因、用户存在、requestID
	now := time.Now()
	var wallet model.UserWallet
	err := s.Core.DB.Transaction(func(tx *gorm.DB) error {
		// ensure wallet
		// credit: UPDATE balance_cents = balance_cents + ?
		// debit:  UPDATE ... WHERE balance_cents >= ?
		// insert ledger idempotency_key = "admin_adjust:"+requestID
		// insert operation_logs within tx
		return nil
	})
	return &wallet, err
}
```

### 12.5 对账 SQL

```sql
SELECT w.user_id, w.balance_cents, COALESCE(SUM(t.amount_cents), 0) AS ledger_sum
FROM user_wallets w
LEFT JOIN wallet_transactions t ON t.user_id = w.user_id
GROUP BY w.user_id, w.balance_cents
HAVING w.balance_cents <> COALESCE(SUM(t.amount_cents), 0);
```

---

## 13. 文件改动清单（实施时）

**后端**

- `backend-go/internal/model/models.go`：新增 `UserWallet`、`WalletTransaction`、`RechargeOrder`
- `backend-go/internal/model/dto.go`：钱包/调账/退款/充值请求 DTO
- `backend-go/internal/store/store.go`：`allModels()`、seed 默认 settings、可选回填
- `backend-go/internal/service/wallet.go`：新建（余额读写、流水、调账、退款、对账）
- `backend-go/internal/service/order.go`：下单开关、`PayOrderWithBalance`、守卫
- `backend-go/internal/service/payment.go`：余额开关、epay 拒绝余额订单、充值支付 URL/回调（二期）
- `backend-go/internal/service/settings_validate.go`：新增设置 schema/校验
- `backend-go/internal/service/core.go`：`Public()` 白名单新增余额开关
- `backend-go/internal/handler/wallet.go`：新建（用户钱包、管理员调账/退款/流水）
- `backend-go/internal/handler/system.go`：余额支付接口、充值 notify/return（二期）
- `backend-go/internal/handler/orders.go`：余额订单不生成 epay URL
- `backend-go/internal/handler/admin.go`：管理员余额接口（或放 wallet.go）
- `backend-go/internal/handler/handler.go`：新增路由
- `backend-go/internal/service/wallet_test.go`、`order_test.go`：单测
- `backend-go/internal/handler/integration_test.go` / `wallet_test.go`：集成测试
- `databaes/kami.sql`、`databaes/kami_mysql56.sql`：同步表结构/settings（文档/手工迁移用）

**前端**

- `src/services/api.js`：`walletApi`、`adminWalletApi`
- `src/components/UserPage.vue`：余额展示、余额支付、钱包 section、充值入口、购买记录重试
- `src/components/SettingsPage.vue`：余额设置 section
- `src/components/NavigationBar.vue`：余额设置子菜单
- `src/components/OrdersManagePage.vue`：支付方式映射、退款入口、余额订单操作限制
- `src/components/UserManagePage.vue`：余额展示、调账弹窗、流水抽屉
- `src/components/PricingManagePage.vue`：可选（按规格开关）
- `src/data/mockData.js`：mock 数据补充
- `dist/`：构建产物，重新 `npm run build` 生成，不手工改

**文档**

- `README.md` / `deployment/`：余额开关、限额、迁移与回滚说明
- 本文档：决策确认后更新状态与最终接口

---

## 14. 验收总标准

1. 余额支付成功：订单 `completed`、卡密已发、`balance_cents` 减少、流水一条，四者金额一致。
2. 任意并发/重试下：余额不为负、同一订单只扣一次、流水不重复。
3. 失败路径：发卡失败/DB 错误时余额与订单完整回滚，无“钱卡两空”。
4. epay 全链路回归通过，旧订单/旧用户无行为变化。
5. 管理员调账/退款有权限、限额、原因、幂等、审计。
6. 开关关闭时前端不出现余额入口，后端不改变旧逻辑。
7. SQLite 全新安装与 MySQL 5.6/8 存量升级均成功，迁移可回滚。
8. 对账 SQL 无差异；异常可定位到具体用户/流水。