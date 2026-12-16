# XXG KAMI · Go 重构版（xxgkami-pro）

小小怪卡密验证系统 —— 由原 **PHP 版本完整迁移为 Go（Gin + GORM）**，并补全原项目路线图中未完成的开发任务。前端保留 Vue 3 + Element Plus，并新增高级功能页、PWA 与微信小程序。

> 原 Java/Spring Boot 版本的说明保留在 `README-pro-original.md`。PHP/Java 原始源码未随本仓库分发，迁移实现仅以本仓库的 Go 代码为准。

---

## ✨ 功能总览

### 核心（与 PHP 版 100% 对齐）
- 卡密生成 / 管理：时间卡、次数卡、批量生成、停用、恢复、删除、改期、改次数
- 卡密验证：标准 SHA1 卡密 + **Advanced AES-GCM + ECDSA-P384 + Argon2id 卡密**
- 设备绑定：首次使用绑定设备、重复验证、机器码校验、同机续期合并（`stack_time_if_same_machine`）
- API Key：密钥管理、专属卡密、卡密加密开关、必填机器码、同机同规格仅一次
- 用户系统：注册、邮箱验证码、登录、找回密码、资料、头像、第三方绑定、会话管理
- 管理后台：用户、卡密、API Key、订单、价格、设置、统计、系统监控、在线用户、内容管理（轮播/功能特性）
- 支付：易支付（Epay）下单 / 异步回调 / 同步跳转，支付关闭时自动发卡
- 官网：首页标题/副标题/版权/联系方式、轮播公告、功能特性、公开统计均由后台设置驱动（`/settings/all`、`/public/slides`、`/public/features`、`/public/stats`）
- 维护模式、邮件通知、备份、操作日志、TOTP 双因素认证

### 原路线图未完成项（本版本已补全）
- ✅ 用户系统完善（邮箱验证、找回密码、第三方登录、会话）
- ✅ 支付系统集成（Epay，可配置）
- ✅ 移动端：**PWA**（可安装到桌面/手机）+ **微信小程序**（`miniapp/`）
- ✅ 高级数据分析：总览、趋势、留存、CSV 导出
- ✅ 多语言：zh-CN / en-US API 文案字典（`/i18n/languages`、`/i18n/messages`）；前端界面当前为中文
- ✅ 插件系统：插件 CRUD、钩子事件分发
- ✅ AI 智能推荐：本地推荐引擎 + OpenAI 兼容接口（可选）
- ✅ 区块链存证：SHA-256 链式存证、完整性校验、锚点
- ✅ 云原生部署：Dockerfile、docker-compose、Kubernetes 清单、HPA
- ✅ 企业级功能：多租户模型与管理 API、OAuth2 客户端、审计日志、会话管理（按租户隔离数据尚未启用）
- ✅ 开放平台：OpenAPI 文档页 `/openapi/docs`、标准 OpenAPI 接口 `/v1/use_card`

### 实现边界（避免误解）
- 插件系统是 **HTTP Webhook 分发**（按钩子事件 POST 到插件地址），不是可执行沙箱运行时。
- 区块链存证是 **本地 SHA-256 链**（存证、校验、锚点），不连接公链。
- 多租户提供租户/客户端模型与管理 API，现有卡密/订单等业务表尚未按 `tenant_id` 做强制隔离。
- 前端 i18n 切换未实现；后端文案字典已提供。
- 移动端为 PWA + 微信小程序，不含原生 iOS/Android App。
- 生产环境注册/找回密码需要先在「通知管理」配置可用的 SMTP；未配置时后台不会泄露验证码（`GIN_MODE=release`）。
- AI 助手默认使用本地规则分析；接入 OpenAI 兼容服务需配置 `ai_api_url` / `ai_api_key` / `ai_model`。

---

## 🧱 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Go 1.25+ / Gin v1.12 / GORM v1.31 |
| 数据库 | MySQL 8+（生产）/ SQLite（开发、单机、测试，纯 Go 驱动） |
| 认证 | JWT（Access 1h + Refresh 7d）、BCrypt、TOTP |
| 加密 | AES-256-GCM、ECDSA P-384、Argon2id、SHA-1/SHA-256 |
| 前端 | Vue 3、Vite 7、Element Plus、Axios |
| 移动端 | PWA、微信小程序原生 |
| 部署 | Docker / docker-compose / Kubernetes |

---

## 📁 目录结构

```
.
├── backend-go/                 # Go 后端（唯一后端实现）
│   ├── cmd/server/             # 服务入口
│   ├── cmd/install/            # 命令行安装器（初始化库 + 管理员 + .env）
│   ├── internal/
│   │   ├── config/             # 环境变量配置
│   │   ├── handler/            # Gin 路由与 HTTP 处理器
│   │   ├── middleware/         # CORS / JWT / 限流 / 指标 / i18n
│   │   ├── model/              # GORM 模型与 DTO
│   │   ├── service/            # 业务服务（认证、卡密、订单、支付、插件、AI…）
│   │   ├── store/              # 数据库初始化、迁移、种子数据
│   │   ├── util/               # JWT、TOTP、加密、卡密混淆
│   │   └── i18n/               # 中英文文案
│   └── data/                   # SQLite 数据文件（开发）
├── src/                        # Vue 3 前端
│   └── components/AdvancedPage.vue  # 数据分析 / AI / 插件 / 区块链 / 开放平台
├── miniapp/                    # 微信小程序
├── public/                     # 静态资源、PWA manifest、service worker
├── deployment/                 # nginx.conf、k8s.yaml
├── databaes/                   # 原始 SQL 参考
├── Dockerfile
└── docker-compose.yml
```

---

## 🚀 快速开始

### 方式一：SQLite（零依赖，推荐本地体验）

```bash
cd backend-go
go run ./cmd/install -driver sqlite -dsn data/kami.db -admin admin
go run ./cmd/server
# 浏览器打开 http://localhost:8080
```

安装器会打印随机管理员密码，并写入 `backend-go/.env`。

### 方式二：MySQL（生产）

```sql
CREATE DATABASE kami CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
```

```bash
cd backend-go
go run ./cmd/install \
  -driver mysql \
  -dsn "root:你的密码@tcp(127.0.0.1:3306)/kami?charset=utf8mb4&parseTime=True&loc=Local" \
  -admin admin
go run ./cmd/server
```

首次启动自动建表、写入默认设置/价格/首页数据（幂等，可重复执行）。

### 前端开发 / 构建

```bash
npm install
npm run dev      # 开发服务器 http://localhost:5173，/api 代理到 8080
npm run build    # 产物 dist/，由 Go 服务自动托管
```

### 测试

```bash
cd backend-go
go build ./...
go vet ./...
go test ./...          # 集成测试使用临时 SQLite，无需 MySQL
```

---

## ⚙️ 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `PORT` | `8080` | HTTP 端口 |
| `CONTEXT_PATH` | `/api` | API 前缀 |
| `DB_DRIVER` | `mysql` | `mysql` / `sqlite` |
| `DB_DSN` | 无（MySQL 必填） | 数据库连接串；MySQL 未设置时拒绝启动 |
| `JWT_SECRET` | 无（必填） | HS256 签名密钥，至少 32 字符；未设置时拒绝启动 |
| `SEED` | `false` | 是否写入演示设置/价格等种子数据 |
| `SEED_ADMIN_PASSWORD` | 无 | 仅在显式设置时创建一次性 `admin` 账号，首次登录后请立即修改 |
| `ACCESS_TTL_MIN` / `REFRESH_TTL_MIN` | `60` / `10080` | Token 有效期（分钟） |
| `UPLOAD_DIR` / `BACKUP_DIR` / `LOG_DIR` / `KEY_DIR` | `uploads` 等 | 数据目录 |
| `SITE_URL` | `http://localhost:5173` | 站点地址（支付回调、邮件链接），生产环境请改为实际域名 |
| `CORS_ORIGINS` | `*` | 允许跨域来源 |
| `TRUSTED_PROXIES` | 空 | 可信反向代理 IP/CIDR（逗号分隔）；默认不信任任何代理，限流/审计使用真实 ClientIP |
| `HTTP_READ_TIMEOUT_SEC` / `HTTP_WRITE_TIMEOUT_SEC` / `HTTP_IDLE_TIMEOUT_SEC` | `15` / `30` / `60` | HTTP 读/写/空闲超时（秒） |
| `HTTP_MAX_HEADER_BYTES` / `HTTP_MAX_BODY_BYTES` | `1048576` / `2097152` | 请求头与普通请求体上限（字节） |
| `UPLOAD_MAX_BODY_BYTES` | `33554432` | 上传路由请求体上限（字节，默认 32 MiB） |
| `GIN_MODE` | `release` | Gin 运行模式 |

完整示例见 `backend-go/.env.example`。

---

## 🔌 API 一览（前缀 `/api`）

所有响应统一为 `{ success, message, data }`（个别兼容原版的接口除外）。

- `POST /auth/admin/login`、`POST /auth/user/login`、`POST /auth/refresh`、`POST /auth/register` …
- `GET/POST/PUT/DELETE /admin/users`、`/admin/apikeys`、`/admin/slides`、`/admin/features`、`POST /admin/upload`
- `POST /cards/admin/create`、`GET /cards/admin/all`、`POST /cards/use`、`GET /cards/trend`
- `GET /settings/all`、`POST /settings/save`
- `GET /public/slides`、`GET /public/features`、`GET /public/stats`、`GET/POST /public/cards/query`（官网公开内容/卡密查询）
- `GET /stats/dashboard`、`GET /stats/user-activity`
- `GET/POST /orders`、`GET /orders/admin/all`、`POST /orders/admin/updateStatus`
- `GET/POST /pricing`、`GET/PUT /user/profile`、`POST /user/avatar`
- `GET /maintenance/status`、`POST /backup/create`
- `POST /v1/use_card`（开放 API，支持 `X-API-KEY`）
- `GET/POST /verify.php`、`GET/POST /query.php`（兼容原 PHP 验证接口）
- `POST /custom/{apiKey}/use`（自定义返回格式接口）
- 余额：`GET /user/wallet`、`GET /user/wallet/transactions`、`POST /payment/balance`、`POST /payment/recharge`、`GET /user/recharge/orders`、`GET|POST /payment/recharge/notify`、`GET|POST /payment/recharge/return`
- 余额管理：`GET /admin/users/:id/wallet`、`GET /admin/users/:id/wallet/transactions`、`GET /admin/wallet/transactions`、`POST /admin/users/:id/wallet/adjust`、`POST /admin/orders/:orderNo/refund`（后两者仅 super_admin）
- 高级：`/analytics/*`、`/ai/*`、`/plugins/*`、`/blockchain/*`、`/tenants/*`、`/oauth-clients/*`、`/i18n/*`
- 健康检查：`GET /api/health`

### 卡密验证示例

```bash
curl -X POST http://localhost:8080/api/v1/use_card \
  -H "Content-Type: application/json" \
  -H "X-API-KEY: <你的API密钥>" \
  -d '{"card_key":"<卡密>","device_id":"device-001","machine_code":"PC-ABC"}'
```

---

## 💰 余额支付

余额模块默认关闭，需在“系统设置 → 支付设置”中同时开启：

- `balance_enabled`：启用余额账户（用户可查看余额/流水）
- `balance_pay_enabled`：启用余额支付（下单时可选择余额支付）
- `balance_recharge_enabled`：启用用户自助充值（需同时开启 `balance_enabled`；二期功能，默认关闭）
- `balance_admin_adjust_limit_cents`：管理员单笔调账上限（整数分）
- `balance_max_cents`：单用户余额上限（整数分，0 表示不限制）

管理端入口：“用户管理 → 余额/流水”，可查看任意用户余额与流水；**充值/扣减、退款撤销仅 `super_admin` 可操作**，`admin` 只读。所有金额以整数分存储，页面按元展示。

用户自助充值：用户中心“我的余额 → 充值”，单笔 1-100000 元，走 epay 支付；回调地址 `/api/payment/recharge/notify` 独立于订单支付回调，到账金额以服务端充值单 `amount_cents` 为准并精确校验。充值记录可在余额页查看。

退款规则：仅 `completed` 的余额支付订单可退款；任一卡密已使用或停用则整单拒绝退款；未使用卡密退款后会停用；退款幂等键为 `refund:<订单号>`，重复提交不会重复到账。

防绕过守卫：余额订单无法通过管理员"完成订单"、epay 回调、`/payment/pay` 或直接改状态为 `refunded` 绕过扣款/退款校验，只能走 `POST /payment/balance`（扣款发卡）与 `POST /admin/orders/:orderNo/refund`（退款）两条路径。

对账命令（校验 `user_wallets.balance_cents` 与 `wallet_transactions` 最新 `balance_after_cents`、流水累加是否一致，以及余额是否为负）：

```bash
cd backend-go
go run ./cmd/reconcile
# 退出码 0=一致，1=发现差异，2=执行失败
```

---

## 🐳 Docker 部署

```bash
export MYSQL_ROOT_PASSWORD='请设置强 root 密码'
export MYSQL_PASSWORD='请设置强应用数据库密码'
export DB_DSN="xxgkami:${MYSQL_PASSWORD}@tcp(mysql:3306)/kami?charset=utf8mb4&parseTime=True&loc=Local"
export JWT_SECRET="$(openssl rand -hex 32)"
# 首次部署可临时设置 SEED=true 与 SEED_ADMIN_PASSWORD='一次性强密码' 创建管理员
docker compose up -d --build
# 访问 http://localhost:8080
```

## ☸️ Kubernetes

```bash
kubectl apply -f deployment/k8s.yaml
# 修改 deployment/k8s.yaml 中的镜像、域名、Secret 后部署
```

---

## 🔁 PHP → Go 迁移对照

| PHP | Go |
|---|---|
| `api/verify.php` | `internal/handler/legacy.go` → `GET/POST /api/verify.php`（保持原 `code/message/data` 协议与 SHA1 加盐卡密兼容） |
| `/api/cards/use`、`/api/v1/use_card` | `internal/handler/cards.go`（新版验证接口） |
| `admin.php` / `home/index.php` | `handler/auth.go` + `handler/cards.go` + Vue 管理端 |
| `home/settings.php` | `handler/settings.go` |
| `home/api_settings.php` | `handler/admin.go`（API Key） |
| `home/stats.php` | `handler/stats.go` |
| `install/index.php` | `cmd/install` + `store.Seed` |
| `config.php`（安装生成） | 环境变量 + `.env` |
| `password_verify` | `util.VerifyPassword`（BCrypt，兼容明文） |
| `sha1($card_key . 'xiaoxiaoguai_card_system_2024')` | `legacyCardSalt` + `util.SHA1Hex`（兼容旧库；新卡仍使用 `sha1(card_key)`） |

数据库结构保持兼容：`cards`、`admins`、`settings`、`api_keys`、`orders`、`users` 等表名与既有字段不变，并新增 `orders.duration`、`orders.total_count`、`orders.trade_no`（唯一索引）；可直接接管 PHP 版数据（先备份）。

---

## 🔒 安全建议

1. 生产环境务必设置强随机 `JWT_SECRET` 与数据库密码；服务不会使用内置弱默认值。请使用 `cmd/install` 创建管理员（或首次启动时显式设置 `SEED_ADMIN_PASSWORD`），系统不会生成固定的默认管理员密码。
2. 通过 HTTPS 反向代理对外服务，限制 `/api/admin/**` 来源。
3. 定期执行 `POST /api/backup/create` 并异地保存。
4. `keys/` 目录包含 AES/ECDSA 主密钥，请纳入密钥管理与备份策略。
5. 升级 Go 依赖：`cd backend-go && go get -u ./... && go mod tidy`。

---

## 版权声明

本项目版权归原作者「小小怪」所有。

© 2025 小小怪. All Rights Reserved.
