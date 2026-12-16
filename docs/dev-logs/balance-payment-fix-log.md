# 余额支付功能实施记录

## P1 数据层

- 阶段：P1 数据层（模型 + 迁移 SQL + 设置项）
- 文件：
  - `backend-go/internal/model/models.go`：新增 `UserWallet`、`WalletTransaction`
  - `backend-go/internal/model/dto.go`：新增余额支付/调账/退款请求 DTO
  - `backend-go/internal/store/store.go`：`allModels()` 注册新模型；seed 新增 `balance_enabled`、`balance_pay_enabled`、`balance_admin_adjust_limit_cents`、`balance_max_cents`
  - `backend-go/internal/service/settings_validate.go`：新增余额设置 schema 与范围校验
  - `backend-go/internal/service/core.go`：公开设置白名单加入 `balance_enabled`、`balance_pay_enabled`
  - `backend-go/internal/service/wallet.go`：新增钱包服务（整数分换算、懒创建、流水查询、调账、退款）
  - `databaes/kami.sql`、`databaes/kami_mysql56.sql`：新增 `user_wallets`、`wallet_transactions` 建表 SQL 与余额设置默认值
- 验证结果：`gofmt`、`go build ./...`、`go vet ./...`、`go test ./...` 全部通过。

## P2 余额支付

- 阶段：P2 余额支付（下单开关、余额支付事务、守卫、用户端 API）
- 文件：
  - `backend-go/internal/service/payment.go`：新增 `BalanceEnabled`、`BalancePayEnabled`；`CreatePaymentURL` 拒绝余额订单
  - `backend-go/internal/service/order.go`：下单开关支持 epay/余额任一开启；新增 `PayOrderWithBalance` 单事务（抢占订单→条件扣减→幂等流水→发卡→completed，失败全回滚）；`CompleteOrderWithTradeNo` 增加余额订单守卫；`UpdateStatus` 禁止余额订单直接改 `refunded`
  - `backend-go/internal/handler/wallet.go`：新增用户余额查询、流水、余额支付接口
  - `backend-go/internal/handler/handler.go`：新增用户/管理端钱包路由
  - `backend-go/internal/handler/orders.go`：余额订单不生成 epay 支付 URL
  - `backend-go/internal/handler/system.go`：`PaymentPay` 拒绝余额订单
  - `backend-go/internal/handler/wallet_payment_test.go`：余额支付端到端、幂等、并发同单、余额不足、发卡失败回滚、开关关闭、越权测试
- 验证结果：`gofmt`、`go build ./...`、`go vet ./...`、`go test ./...` 全部通过（handler 包 56.2s）。
- 备注：SQLite 并发测试偶发 `SQLITE_BUSY`；当前实现保证账本只有一条、余额不为负，生产使用 MySQL，SQLite busy_timeout 加固列入遗留风险。

## P3 管理端资金操作

- 阶段：P3 管理端资金操作（super_admin 调账/退款、admin 只读、审计）
- 文件：
  - `backend-go/internal/service/wallet.go`：调账/退款事务、限额、幂等、`wallet_transactions` + `operation_logs` 双写
  - `backend-go/internal/handler/wallet.go`：用户/管理员余额查询、流水、调账、退款 handler
  - `backend-go/internal/handler/handler.go`：管理端钱包与退款路由
  - `backend-go/internal/middleware/middleware.go`：新增 `RequireSuperAdmin`（按数据库 role 校验，兼容历史 admin token）
  - `backend-go/internal/handler/wallet_admin_test.go`：调账/限额/幂等/RBAC/退款/已使用卡密测试
- 验证结果：`gofmt`、`go build ./...`、`go vet ./...`、`go test ./...` 全部通过（handler 包 64.1s）。
- 权限：`GET /api/admin/users/:id/wallet`、`GET .../wallet/transactions`、`GET /api/admin/wallet/transactions` 允许 admin/super_admin；`POST .../wallet/adjust`、`POST /api/admin/orders/:orderNo/refund` 仅 super_admin。
- 退款规则：仅 completed 的余额订单；已使用/停用卡密不可退；未使用卡密退款后默认停用；退款幂等键 `refund:<orderNo>`。

## P4 前端改造

- 阶段：P4 前端余额展示、余额支付、管理端调账/流水
- 文件：
  - `src/services/api.js`：新增 `walletApi`（余额、流水、余额支付）与 `adminWalletApi`（用户余额/流水、全局流水、调账、退款）
  - `src/components/UserPage.vue`：侧边栏“我的余额”、余额与流水展示、购买页余额支付选项与确认、余额不足提示、购买记录支付方式列、订单详情支付方式
  - `src/components/SettingsPage.vue`：支付设置新增 `balance_enabled`、`balance_pay_enabled`、单笔调账上限、单用户余额上限，保存时按后端 schema 转字符串
  - `src/components/UserManagePage.vue`：用户卡片新增“余额/流水”入口，余额与流水弹窗；仅 `isSuperAdmin` 显示“调账”按钮与调账弹窗
  - `src/components/OrdersManagePage.vue`：订单支付方式中文展示；余额订单隐藏“完成”按钮；super_admin 显示余额订单“退款”按钮
  - `backend-go/internal/service/auth.go`：管理员登录/用户信息返回新增 `isSuperAdmin` 标志（不改变既有 `role: "admin"` 兼容性）
- 验证结果：`npm run build` 通过（Vite 7.1.6，1604 modules，14.1s）；后端 `gofmt`、`go build ./...`、`go vet ./...`、`go test ./...` 全部通过（handler 包 64.2s）。
- 说明：余额充值一期不提供用户自助入口，页面提示联系管理员；用户端余额展示依赖 `GET /api/user/wallet`。

## P6 加固与上线准备

- 阶段：P6 加固（SQLite busy_timeout/写重试、对账脚本与测试、文档）
- 文件：
  - `backend-go/internal/store/store.go`：SQLite DSN 自动追加 `_pragma=busy_timeout(5000)` 与 `_pragma=journal_mode(WAL)`（`withSQLitePragmas`）
  - `backend-go/internal/service/retry.go`（新增）：`withSQLiteRetry` 对 `database is locked`/`SQLITE_BUSY` 做 3 次指数退避重试（50/100/200ms）
  - `backend-go/internal/service/wallet.go`、`order.go`：钱包查询、调账、退款、余额支付事务接入重试
  - `backend-go/internal/service/wallet_reconcile.go`（新增）：`ReconcileWallets` 校验钱包余额与最新流水 `balance_after_cents`、流水累加、负余额、孤立流水
  - `backend-go/cmd/reconcile/main.go`（新增）：对账命令，退出码 0/1/2
  - `backend-go/internal/handler/wallet_reconcile_test.go`（新增）：充值+消费+退款后对账一致、篡改流水可检出
  - `backend-go/internal/store/store_test.go`（新增）：校验 SQLite `busy_timeout>=5000` 与 `journal_mode=wal`
  - `README.md`：新增“余额支付”小节（开关、调账入口、退款规则、对账命令）
- 验证结果：`gofmt`、`go build ./...`、`go vet ./...`、`go test ./...` 全部通过（handler 24.3s、service 1.0s、store 0.35s）；`npm run build` 通过（11.07s）。

## P5 用户充值（二期）

- 阶段：P5 用户充值（recharge_orders、独立回调、充值查询、前端充值弹窗/记录）
- 文件：
  - `backend-go/internal/model/models.go`：新增 `RechargeOrder` 模型（recharge_no 唯一、trade_no 唯一、金额整数分、状态、支付方式、时间）
  - `backend-go/internal/model/dto.go`：新增 `RechargeRequest`（amountCents、paymentMethod）
  - `backend-go/internal/service/recharge.go`（新增）：`RechargeService`；`RechargeEnabled`（需同时开启 balance_enabled 与 balance_recharge_enabled）；`CreateRechargePaymentURL`（单笔 1-100000 元、epay 签名、独立回调地址 `/api/payment/recharge/notify`）；`HandleRechargeNotify`（验签、TRADE_SUCCESS、pid、金额精确校验）；`completeRechargeWithTradeNo` 单事务（pending→processing 抢占、加余额、余额上限、幂等流水 `recharge:<rechargeNo>`、completed）；`ListRechargeOrders`
  - `backend-go/internal/service/wallet.go`：新增流水类型 `WalletTxRecharge`
  - `backend-go/internal/service/settings_validate.go`、`core.go`、`store/store.go`：新增 `balance_recharge_enabled` 默认 false，并加入公开设置白名单
  - `databaes/kami.sql`、`databaes/kami_mysql56.sql`：新增 `recharge_orders` 建表 SQL 与 settings 267 `balance_recharge_enabled`
  - `backend-go/internal/handler/recharge.go`（新增）：创建充值、充值回调、充值同步跳转、我的充值记录
  - `backend-go/internal/handler/handler.go`：新增 `/payment/recharge`、`/payment/recharge/notify`、`/payment/recharge/return`、`/user/recharge/orders` 路由
  - `backend-go/internal/service/recharge_test.go`（新增）：回调幂等重放、金额篡改拒绝、并发回调只入账一次、开关关闭与金额上下限
  - `src/services/api.js`：`walletApi` 新增 `createRecharge`、`getRechargeOrders`
  - `src/components/UserPage.vue`：余额页“充值”按钮、充值弹窗（金额/支付方式）、充值记录表、`?recharge=success` 回跳刷新
  - `src/components/SettingsPage.vue`：支付设置新增“启用用户自助充值”开关
- 验证结果：`gofmt`、`go build ./...`、`go vet ./...`、`go test ./...` 全部通过（handler 32.9s、service 2.8s、store 0.9s）；`npm run build` 通过（Vite 7.1.6，11.66s）。
- 说明：充值回调与余额支付共用 epay 签名体系但使用独立回调路由；充值到账金额以服务端订单 `amount_cents` 为准，回调金额必须精确一致。
