# Go 卡密系统修复记录（P0 / P1 / P2）

- 批次：P0（仅修复 `golang-pro-review-report.md` 中 P0 清单；未执行 P1/P2）
- 日期：2026-12-16
- 项目根目录：`D:\WorkSpace\IdeaProjects\xxgkami`
- 说明：本次只修改 P0 相关文件；未修改 `golang-pro-review-report.md`。

## 验证结果

在 `D:\WorkSpace\IdeaProjects\xxgkami\backend-go` 执行：

- `gofmt -w`：已对本次修改的 Go 文件执行
- `go build ./...`：通过，exit 0
- `go vet ./...`：通过，exit 0
- `go test ./...`：通过；仅 `internal/handler` 有测试，耗时约 17.797s，其余包为 `[no test files]`
- 针对性测试：`TestPublicSettingsHidesSecrets`、`TestCompleteOrderUsesServerSnapshot`、`TestCompleteOrderIsIdempotent` 均 PASS
- `go test -race ./internal/handler`：当前环境无法编译 `runtime/cgo`（`gcc: fatal error: cannot execute 'cc1': CreateProcess: No such file or directory`），未能执行；不是源代码测试失败

## P0 逐项记录

### C-1 默认 JWT 密钥

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/config/config.go:64-113`（`DB_DSN`、`JWT_SECRET` 默认值改为空；新增 `MinJWTSecretLength=32` 与 `ValidateJWTSecret`，拒绝空、短于 32 字符及旧版公开占位值）
  - `backend-go/cmd/server/main.go:27-29`（启动时校验 `JWT_SECRET`，失败 `log.Fatalf("invalid JWT configuration: %v", err)`）
  - `backend-go/internal/util/jwt.go:53-99`（`Parse` 先解析 header 并强制 `alg == "HS256"`，再验 HMAC；校验 `iss` 与 token 过期）
  - `Dockerfile:30-31`、`docker-compose.yml:31-32`、`deployment/k8s.yaml:12-18`、`backend-go/.env.example:8-13`、`README.md:146-147`
- 修复说明：移除硬编码 JWT 密钥和部署清单中的弱默认值；`JWT_SECRET` 必须由环境或 Secret 注入，少于 32 字符直接拒绝启动；JWT 解析增加算法白名单和 issuer 校验。
- 注意：已有部署若仍使用旧 `.env` 的默认密钥，升级后会拒绝启动，需要重新生成至少 32 字符随机密钥（例如 `openssl rand -hex 32`）。

### C-2 默认管理员固定密码

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/config/config.go:34,85-86`（新增 `SeedAdminPassword`，默认 `SEED=false`）
  - `backend-go/internal/store/store.go:122-200`（`SeedOptions{AdminPassword}`；仅当数据库无管理员且显式提供密码时才创建 `admin`；否则只打印警告，不记录密码）
  - `backend-go/cmd/install/main.go:34-45,52-86`（安装器先生成一次性密码，传给 `Seed`；`-password` 为空时生成随机密码；写出的 `.env` 固定 `SEED=false`）
  - `Dockerfile:30`、`docker-compose.yml:34`、`README.md:149,197,232`
- 修复说明：删除固定 `admin/password` 默认账号及明文日志；首次创建管理员必须显式设置 `SEED_ADMIN_PASSWORD` 或运行安装器；安装器生成的密码只用于初始化。
- 注意：新部署默认没有管理员，需要执行 `cmd/install` 或首次启动时显式配置；已有数据库中的管理员不会被覆盖。

### H-14 默认数据库 root 凭据

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/config/config.go:70`（`DB_DSN` 默认空）
  - `backend-go/internal/store/store.go:35-44`（`DB_DRIVER=mysql` 且 `DB_DSN` 为空时返回 `DB_DSN is required when DB_DRIVER=mysql; refusing to use a built-in root credential`）
  - `docker-compose.yml:6-15,31`（MySQL root/应用密码与 `DB_DSN` 均为必填变量）
  - `deployment/k8s.yaml:12-18`、`backend-go/.env.example:8-10`、`README.md:146,193-196`
- 修复说明：移除 `root:password` 默认 DSN 和 compose 默认 root 密码；MySQL 配置不完整时 fail-fast；SQLite 模式仍允许默认 `data/kami.db`。
- 注意：`docker compose up` 前必须设置 `MYSQL_ROOT_PASSWORD`、`MYSQL_PASSWORD`、`DB_DSN`、`JWT_SECRET`。

### C-3 订单规格篡改

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/model/models.go:148-162`（`Order` 新增 `Duration`、`TotalCount`、`TradeNo`）
  - `backend-go/internal/service/order.go:32-68`（`CreateOrder` 按服务端 `card_pricing` 计算并写入规格快照；`CardSpec` 仅作展示字段并由 pricing 覆盖）
  - `backend-go/internal/service/order.go:233-235`（`CompleteOrderWithTradeNo` 只使用 `order.Duration` / `order.TotalCount`，不再解析客户端 `CardSpec`）
  - `backend-go/internal/handler/integration_test.go:323-354`（新增 `TestCompleteOrderUsesServerSnapshot`：创建 30 天订单后篡改数据库 `card_spec` 为 `180天`，完成订单仍生成 30 天卡）
- 修复说明：订单规格和价格均由服务端定价表生成并落库；完成订单只信任快照，客户端无法通过 `card_spec` 改变发卡时长/次数。
- 注意：本批按安全要求严格只使用快照；升级前已存在且 `Duration`/`TotalCount` 都为 0 的旧 pending 订单需要人工处理或后续补迁移脚本。这是已记录的兼容性遗留，不是本批新代码的解析回退。

### C-4 支付回调重复发卡 / trade_no 幂等

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/model/models.go:162`（`TradeNo *string`，`uniqueIndex`）
  - `backend-go/internal/service/order.go:183-282`（`CompleteOrderWithTradeNo`：条件更新 `status='pending' -> 'processing'` 抢占；`RowsAffected == 1` 才继续；发卡和 `completed` 更新在同一事务；失败回退 `processing -> pending`；重复回调返回 `fulfilled=false`）
  - `backend-go/internal/service/payment.go:93-123`（回调校验签名、金额后传递 `trade_no`，仅首次完成时派发 `payment.notify` / 链记录）
  - `databaes/kami.sql:242-256`、`databaes/kami_mysql56.sql:266-280`（`orders` 增加 `duration`、`total_count`、`trade_no` 唯一索引）
  - `backend-go/internal/handler/integration_test.go:356-380`（`TestCompleteOrderIsIdempotent`：同一订单重复完成只发一次卡）
- 修复说明：支付回调通过原子状态抢占避免并发重复发卡；`trade_no` 唯一约束防止同一支付流水重复使用；发卡与订单完成同事务，失败可重试。
- 注意：管理员手工完成订单没有 `trade_no` 时仍走 `CompleteOrder`，依赖订单状态幂等；历史 pending 订单需要确认不会重复回调。

### H-1 公开 settings 泄露

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/core.go:43-77`（`All()` 排除 `bind_token:` 前缀；`Public()` 只返回展示/登录公开字段白名单）
  - `backend-go/internal/handler/settings.go:12-24`（非管理员返回 `Public()`，管理员/超级管理员才返回 `All()`）
  - `backend-go/internal/handler/integration_test.go:117-135`（`TestPublicSettingsHidesSecrets` 验证匿名响应不含 `epay_key`、`smtp_password`、`oauth_appkey`、`wechat_secret`、`ai_api_key`、`bind_token:1`）
- 修复说明：匿名 `/api/settings/all` 不再返回任何 SMTP、支付、OAuth、微信、AI、绑定 token 等密钥；管理员页面仍可读取完整设置。
- 注意：公开白名单已覆盖前端首页/登录页实际读取字段；以后新增公开设置字段必须加入 `Public()` 白名单。

### H-3 同机续期 IDOR

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/card.go:337-380`（`findStackAnchor` 增加归属约束：用户卡按 `creator_type=user + creator_id`，API Key 卡按 `api_key_id`；无归属标记的 legacy/admin 卡不参与续期）
  - `backend-go/internal/service/card.go:383-448`（`extendAnchor` 事务化；调用方返回的 anchor `CardKey` 经 `maskCardKey` 脱敏，不再返回完整卡密）
  - `backend-go/internal/handler/cards.go:159-189`（UseCard 响应仍返回本次使用的卡对象；续期场景返回的是已脱敏 anchor）
- 修复说明：同机续期只能合并到同一用户或同一 API Key 的卡，避免跨用户读取/消耗他人卡密；响应不再泄露 anchor 完整卡密。
- 注意：`cards` 表没有 `user_id` 字段，因此使用 `creator_type/creator_id` 作为用户归属；如果后续新增 `user_id`，应同步收紧查询条件。旧数据中无 `creator_id` 的卡不参与同机续期，这是安全侧默认。

### H-7 卡密次数原子扣减

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/card.go:290-334`（`useCountCard` 使用 `UPDATE ... SET remaining_count = remaining_count - 1 WHERE id=? AND remaining_count>0 AND status IN (0,1)` 并检查 `RowsAffected`；高级卡 `CardStatus` 条件扣减与 `Card` 更新同事务）
  - `backend-go/internal/service/card.go:520-560`（`useAdvancedCard` 次数分支同样事务化，先条件扣 `CardStatus.remain_count`，再条件扣 `Card.remaining_count`）
- 修复说明：次数扣减改为数据库原子条件更新，读到的旧值不能造成并发超发；失败返回“卡密次数已用尽”。
- 注意：标准卡仍保留进程内 `cardUseMu`（现有设计），但计数扣减本身已不依赖锁；多实例部署时以数据库条件更新为准。

### H-8 同机续期事务化

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/card.go:383-438`（`extendAnchor` 在单一事务中更新 anchor 的 `expire_time/status`、高级卡 `CardStatus`、被续期卡的 `status=0 -> 4`，并对状态变更检查 `RowsAffected`）
- 修复说明：任一步失败都会回滚，避免出现 anchor 已延期但被续期卡未标记、或重复续期的问题；被续期卡使用条件状态更新防止并发重复合并。
- 注意：anchor 与 consumed 卡的状态变更现在同事务；后续如增加更多副作用（通知、链记录）仍应放在事务提交后执行。

## 本批未修复（按 team-lead 要求未开始 P1/P2）

- 旧 pending 订单缺少规格快照时无法自动完成（见 C-3 注意事项）。
- H-4 公开下单仍信任客户端 `userId` 且支付关闭时免费发卡。
- H-13 k8s `replicas: 2` 与 RWO PVC 组合。
- 时间卡激活路径仍有部分非事务写入（`useTimeCard` 普通新卡激活、`activateAdvancedExpire`）。
- 其他 P1/P2 项继续按 `golang-pro-review-report.md` 处理，需等待确认后再执行。

---

# Go 卡密系统 P1 修复记录

- 批次：P1（按 team-lead 2026-12-16 的 P1 清单执行；本次未修改 `golang-pro-review-report.md`）
- 日期：2026-12-16
- 范围：H-2、H-4、H-5、H-6、H-9、H-10、H-11、H-12、H-13、M-1、M-2（全部 11 项）
- 说明：保留现有 HTTP API 响应字段兼容性；仅对明确要求脱敏的 `refresh token` / session token 字段改变返回内容。未开始 P2。

## 验证结果

在 `D:\WorkSpace\IdeaProjects\xxgkami\backend-go` 执行：

- `gofmt -w ./cmd ./internal`：通过
- `go build ./...`：通过，exit 0
- `go vet ./...`：通过，exit 0
- `go test -count=1 ./...`：通过；仅 `internal/handler` 有测试，耗时约 28.642s，其余包为 `[no test files]`
- 重点新增/更新测试：`TestAdvancedCardRoundTrip`（advanced 数据库仅存 marker、列表脱敏、生成响应仍返回完整 key）、`TestLegacyVerifyRejectsOtherApiKeyCard`、`TestLegacyVerifyRequiresMachineCodeBeforeBinding`、`TestOrderWithoutPaymentRejectsNonAdmin`、`TestUserRefreshRotationRejectsReplay` 均通过

## P1 逐项记录

### H-2 Advanced 卡密明文入库

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/card.go:108-150`（`createAdvancedCardsTx` 不再把完整 advanced 卡密写入 `cards.card_key`；落库值改为 `advanced:<cardHash>` marker，`encrypted_key` 存 hash；仅事务提交后在内存 `cards` 中恢复完整 key 供生成接口一次性返回）
  - `backend-go/internal/service/card.go:118-131`（每张卡 `CardCipher.Salt` 改为 `util.RandomHex(16)`，不再使用固定 `"global"`）
  - `backend-go/internal/service/card.go:560-578`（`maskCardKeys`/`maskCardKey`：后台列表和详情对 `encryption_type=advanced` 返回掩码；标准卡保持原有完整 key 兼容行为）
  - `backend-go/internal/service/card.go:810-826`（`notifyCardConsumed` 对 advanced 不将 marker 当作可用卡密写入 order LIKE/邮件路径，只记录脱敏值和链上事件）
  - `backend-go/internal/handler/cards.go:80-101`（生成接口响应仍使用内存中的完整卡密）
- 修复说明：数据库泄露不再直接获得可使用的 advanced 卡密；生成响应仍一次性返回完整 key，列表/详情只显示掩码。旧 advanced 数据需要按新格式重新生成或执行迁移脚本后才能享受该约束。

### H-4 公开下单身份与免费发卡

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/handler/orders.go:10-46`（非管理员/未登录忽略 body 的 `userId`/`username`，使用 `currentUserID` 与当前用户名；无身份时 `userID=0`、`username=guest`）
  - `backend-go/internal/service/order.go:27-88`（新增 `CreateOrderAs(req, isAdmin)`：普通用户数量上限 10，管理员 1000；`payment_enabled` 非 true 时普通用户返回 403，不再走免费发卡；管理员保留手工发卡路径）
  - `backend-go/internal/service/order.go:18-23`（`CreateOrder` 保留为兼容包装，内部调用视为管理员）
  - `backend-go/internal/handler/integration_test.go`（新增 `TestOrderWithoutPaymentRejectsNonAdmin`，验证 body 伪造 `userId=999999` 被忽略且不产生订单）
- 修复说明：公开接口不再信任客户端身份字段；支付关闭时普通用户不能免费下单。下单限流仍由路由 `RateLimit(30, time.Minute)` 保持。

### H-5 TOTP 绕过

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/auth.go:33-71`（`LoginAdmin` 仅在 `admin.TotpEnabled` 为 true 时校验 TOTP；`authenticatorLogin` 只影响是否允许启用/展示，不再决定是否校验）
- 修复说明：已启用 TOTP 的管理员即使关闭 authenticatorLogin 也必须提交正确 TOTP。

### H-6 邮箱验证码

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/auth.go:280-337`（`SendEmailCode` 使用 `util.RandomDigits(6)` 的 `crypto/rand` 实现生成验证码；数据库只存 `SHA256(email|type|code|JWTSecret)` 哈希；发送失败删除新记录；保留按邮箱 60 秒/小时 10 次限制；保留旧的有效记录用于小时计数，避免通过“每次删除旧码”绕过限流）
  - `backend-go/internal/service/auth.go:345-374`（`verifyCode` 读取最新记录，校验 5 分钟过期、每邮箱+场景最多 5 次错误尝试、成功后按 `id+code` 条件删除实现一次性消费，失败/过期返回通用错误）
  - `backend-go/internal/model/models.go:212-221`（`VerificationCode.Code` 注释明确为哈希；新增 `Attempts`）
  - `databaes/kami.sql:524-537`、`databaes/kami_mysql56.sql:546-559`（`code varchar(64)`、`attempts int default 0`）
  - `backend-go/internal/handler/integration_test.go:602-624`（重置密码测试改为按哈希公式写入验证码）
- 修复说明：验证码不再可被数据库离线穷举/读取明文；同一邮箱+场景最多 5 次错误尝试，过期或成功即失效。

### H-9 LegacyVerify 安全约束

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/card.go:179-279`（新增 `UseLegacyCard`：校验 `Card.APIKeyID` 专属归属、`RequireMachineCode`、已绑定 machine_code、machine-spec once 规则；未使用卡设备绑定使用条件 `UPDATE ... WHERE status=1 AND (device_id='' OR device_id=?)` 防并发抢绑；再复用 `UseCard` 的原子次数扣减/高级卡校验）
  - `backend-go/internal/service/card.go:35-37`（保留 `LegacyCardSalt` 常量，兼容旧标准卡 salted SHA1 查询）
  - `backend-go/internal/handler/legacy.go:31-98`（LegacyVerify 先校验 API key 状态并统计使用；调用统一 `UseLegacyCard`；错误映射保持原有 code 1/4/5/6/7 语义；legacy 支持 query/form/json 的 `machine_code`）
  - `backend-go/internal/handler/legacy.go:100-166`（`legacyParams` 从 query/form/json 读取四个字段；`LegacyQuery` 返回 HTTP 501 + code 1，不再伪造成功）
  - `backend-go/internal/handler/integration_test.go:540-600`（新增跨 API Key 专属卡拒绝、缺 machine_code 拒绝且不绑定设备测试）
- 修复说明：Legacy 接口不再绕过 API Key 归属、机器码、machine-spec 和次数原子扣减；设备绑定语义仍兼容 `device_id`。

### H-10 OAuth state

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/oauth.go:45-82`（`GetLoginURL(provider, bindUserID)` 使用 `util.RandomHex(32)` 生成 CSPRNG state，创建 10 分钟过期、支持多副本的 `oauth_states` 持久化记录）
  - `backend-go/internal/service/oauth.go:83-180`（`HandleCallback(provider, code, state, ip, userAgent)` 必须提供 state；按 `state+provider+used=false+未过期` 查询并原子 `UPDATE used=true`，缺失/过期/重复使用/跨 provider 全部拒绝；绑定场景校验 social 归属当前用户，注册 token 携带 `bindUserId`）
  - `backend-go/internal/model/models.go:323-333`、`backend-go/internal/store/store.go:90-100`（新增 `OAuthState` 模型并加入 AutoMigrate）
  - `backend-go/internal/handler/system.go:120-163`（OAuthLogin 传递当前用户 ID；OAuthCallback 从 query/PostForm 读取 state 并透传 ClientIP/UserAgent，绑定成功跳转 `?bound=true`）
  - `backend-go/internal/service/user.go:92-120`（`BindSocial` 拒绝不属于当前用户的绑定 token）
  - `databaes/kami.sql:367-383`、`databaes/kami_mysql56.sql:386-402`（`oauth_states` DDL）
- 修复说明：OAuth 回调具备 CSRF state 防护、一次性消费、短过期，并支持多副本数据库共享。

### H-11 可信代理与 HTTP 超时

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/config/config.go:34-42,110-126`（新增 `TRUSTED_PROXIES`、`HTTP_READ_TIMEOUT_SEC`、`HTTP_WRITE_TIMEOUT_SEC`、`HTTP_IDLE_TIMEOUT_SEC`、`HTTP_MAX_HEADER_BYTES`、`HTTP_MAX_BODY_BYTES`、`UPLOAD_MAX_BODY_BYTES`，均有安全默认值）
  - `backend-go/cmd/server/main.go:50-59`（空 `TRUSTED_PROXIES` 归一为 nil 后调用 `SetTrustedProxies`，默认不信任任何代理）
  - `backend-go/cmd/server/main.go:98-107`（`http.Server` 增加 `ReadHeaderTimeout`、`ReadTimeout`、`WriteTimeout`、`IdleTimeout`、`MaxHeaderBytes`）
  - `backend-go/internal/middleware/middleware.go:124-151`（`BodyLimit` 使用 `http.MaxBytesReader`，普通请求 2 MiB、上传/头像路由 32 MiB，超限 413）
  - `backend-go/internal/handler/handler.go:97-99`（全局注册 BodyLimit 在路由最前面）
  - `backend-go/.env.example:32-40`、`README.md:154-157`（同步配置文档）
- 修复说明：限流/审计使用的 `ClientIP` 不再可被任意客户端伪造 X-Forwarded-For 绕过；慢请求和超大请求体有明确上限。

### H-12 SQL 样本凭据

- 状态：fixed
- 改动文件:行：
  - `databaes/kami.sql`、`databaes/kami_mysql56.sql`（删除管理员 bcrypt/access_token/refresh_token、api_keys 明文、cards/card_cipher/card_status 样本 INSERT；保留表结构和纯展示类 settings/features/card_pricing 种子）
  - `databaes/kami.sql:286-287,308-309`、`databaes/kami_mysql56.sql:305-306,327-328`（同时将示例 `smtp_password`、`epay_pid`、`epay_key` 清空，`smtp_email` 改为 `admin@example.com`，避免仓库内的示例凭据被误用）
- 修复说明：仓库 dump 不再包含可直接复用的后台 token、API Key 或卡密样本。

### H-13 k8s 多副本与 RWO

- 状态：fixed
- 改动文件:行：
  - `deployment/k8s.yaml:39-41`（replicas 固定为 1，并注释 RWO keys/uploads 需要 RWX/共享密钥后才能扩容）
  - `deployment/k8s.yaml:138-142`（HPA minReplicas/maxReplicas 均为 1，并保留扩容前置条件说明）
- 修复说明：在 keys/uploads 仍为 `ReadWriteOnce` 时不会出现多 Pod 各自生成不同 AES/ECDSA 密钥导致 advanced 卡密跨 Pod 失效。

### M-1 Refresh 轮换与撤销

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/service/auth.go:133-224`（admin refresh 使用旧 `refresh_token` 条件更新 CAS；user refresh 在事务内先 CAS `users.refresh_token`，再按旧 `refresh_token_hash` 找到单条 session 更新；旧 token 第二次使用返回 401；session 不存在时创建新 session）
  - `backend-go/internal/service/auth.go:226-238`（Logout：用户事务删除 `user_sessions` 并清空 `users` token；管理员清空 `admins` token）
  - `backend-go/internal/service/auth.go:628-646`（`RevokeSession` 事务删除 session 并清空用户 access/refresh token）
  - `backend-go/internal/util/jwt.go:44-51`（JWT 增加随机 `jti`，保证同一秒签发的 access/refresh 不会字节相同，从而每次 refresh 一定产生不同 new refresh token）
  - `backend-go/internal/handler/integration_test.go`（新增 `TestUserRefreshRotationRejectsReplay`：第一次 refresh 成功并返回新 token，旧 refresh 第二次返回 401）
- 修复说明：refresh token 严格单次使用；旧值立即失效；会话撤销会清理持久化 session。`/auth/sessions` 与 `/admin/sessions` 的 token 字段保持脱敏（`json:"-"`）。

### M-2 UserSession 长度与创建错误

- 状态：fixed
- 改动文件:行：
  - `backend-go/internal/model/models.go:225-240`（`SessionToken size:512 uniqueIndex`，新增 `RefreshTokenHash size:64 index`；均不参与 JSON 返回）
  - `databaes/kami.sql:463-477`、`databaes/kami_mysql56.sql:485-499`（`session_token varchar(512)`，新增 `refresh_token_hash varchar(64)` 与索引）
  - `backend-go/internal/service/auth.go:73-130`（LoginUser 使用 `RandomHex(32)` 的 opaque session token，不再把完整 JWT 当 session 主键；`UserSession.Create` 失败记录 `log.Printf("create user session for user %d failed: %v", ...)`，不静默吞掉）
- 修复说明：session token 不再受 JWT 长度影响，数据库字段与模型一致；会话创建失败可观测。

## P1 未完成/后续事项

- 无 P1 项标记 deferred；全部 11 项均为 fixed。
- 已知兼容性注意：旧 advanced 卡密数据需重新生成或迁移；旧 pending 订单缺少规格快照仍需人工处理（沿用 P0 C-3 记录）。
- 未执行 P2；`golang-pro-review-report.md` 未修改。

---

# P2 修复记录（M-3 ~ M-19、L-1 ~ L-15）

- 批次：P2（Medium + Low）
- 日期：2026-12-16
- 说明：P2 在原 P0/P1 记录之后继续执行；`golang-pro-review-report.md` 未修改。

## P2 验证结果

在 `D:\WorkSpace\IdeaProjects\xxgkami\backend-go` 执行：

- `gofmt -w`：已对本次修改的 Go 文件执行
- `go build ./...`：通过，exit 0
- `go vet ./...`：通过，exit 0
- `go test -count=1 ./...`：通过（`internal/handler` 约 45s；`internal/service` 0.85s；`internal/util` 1.45s；其余包 no test files）
- SQL 完整性：用 SQLite AutoMigrate 生成当前模型列并与 `databaes/kami.sql` 比较，24 张业务表无缺失列；`kami_mysql56.sql` 同步新增表/列。

## Medium 逐项状态

- M-3 订单号：fixed。`backend-go/internal/service/order.go:166-184` 改为 `crypto/rand` + UnixMilli，格式 `ORD<13位毫秒><16 hex>`；`createOrderRow` 对 duplicate key 最多重试 5 次。
- M-4 管理员更新卡密上下限：fixed。`backend-go/internal/service/card.go:867-980` `AdminUpdateCard` 校验 duration 1..3650、total_count 1..1000000、remaining_count 0..total_count。
- M-5 管理员接口敏感信息：fixed。`backend-go/internal/handler/admin.go:85-95` ApiKeyList 掩码 APIKey/KeyValue；AllSessions 改为显式 DTO，不返回 session/refresh token。
- M-6 SSRF：fixed。`backend-go/internal/service/plugin.go`、`webhook.go`、`ai.go` 创建/触发前调用 `util.ValidateOutboundURL`，HTTP 客户端改用 `util.NewSafeHTTPClient`；`backend-go/internal/util/safehttp.go` 校验 loopback/private/link-local/metadata/CGNAT 及重定向。
- M-7 在线用户接口：fixed。`backend-go/internal/service/online.go` `onlineMaxSize=5000`、List 对 Username/IP 掩码、`SessionID json:"-"`；`backend-go/internal/handler/system.go` 身份只取登录态，匿名游客 ID 由 IP 哈希生成，`OnlineCheck` 要求登录且仅本人或管理员可查。
- M-8 公开卡密查询/解绑：fixed。`backend-go/internal/service/card.go` `QueryCard`、`PublicMachineBindStatus` 对 machine_code/device_id 掩码；`PublicUnbindMachine(cardKey, actorID, actorIP)` 校验 creator_type=user 归属并写审计。
- M-9 上传校验：fixed。`backend-go/internal/util/image.go` 用 magic bytes 校验 jpeg/png/gif/webp 并限制尺寸/像素；`handler/content.go`、`handler/user.go` 使用 UUID 文件名、真实扩展名、`X-Content-Type-Options: nosniff`。
- M-10 SaveSettings/TestEmail：fixed。`backend-go/internal/service/settings_validate.go` 白名单 + 类型/范围/URL 校验；`core.go` Save 调用校验；`handler/settings.go` TestEmail 只接受收件地址并使用已保存 SMTP 配置；`src/services/api.js` 与 `src/components/NotificationPage.vue` 同步只传 `to`。
- M-11 删除级联：fixed。`backend-go/internal/service/user.go` DeleteUser 事务内置 user cards 停用、pending orders 取消、删 sessions/user_api_keys/social_users；`backend-go/internal/service/card.go` Delete 清理 card_status/card_cipher/machine redemption 并从订单 card_keys 移除。
- M-12 SQL/迁移：fixed（脚本同步）。两份 SQL 已补齐 plugins/blockchain_blocks/tenants/oauth_clients/api_request_logs/oauth_states 及 cards 的 order_no、users.email NULL、orders duration/total_count/trade_no 等；`backend-go/internal/store/store.go:69-100` 根据 MySQL 版本选择 utf8mb4_0900_ai_ci 或 utf8mb4_general_ci。
- M-13 Email 空值：fixed。`backend-go/internal/model/models.go` `User.Email` 增加 `default:null`；SQL 为 NULL DEFAULT NULL；空邮箱使用 `Omit("email")` 写入 NULL。
- M-14 payment_enabled 默认：fixed。`backend-go/internal/store/store.go` 默认 false；`backend-go/internal/service/payment.go` `IsEnabled` 要求开关+epay_api_url/epay_pid/epay_key 全部非空。
- M-15 Advanced 批量上限：fixed。`backend-go/internal/service/card.go` 单次最多 100 张，`advancedBuildSem` 容量 2 限制并发 Argon2。
- M-16 CustomUse 任意字段：fixed。`backend-go/internal/handler/openapi.go:82-129` 只按配置的 variable 参数和 `card_key`/`cardKey` 取值，API Key 只来自 path/header/显式字段；返回卡密字段 mask。
- M-17 TOTP 二次验证：fixed。`backend-go/internal/service/auth.go` TotpSetup 不提前持久化 secret；TotpEnable(id,role,secret,code) 验证后保存；TotpDisable 要求密码或动态码。
- M-18 微信登录：fixed。`backend-go/internal/service/wechat.go:101-160` 检查 wechat_login_enabled、用户 Status、正确处理 JWT 错误、login_count 原子自增。
- M-19 测试覆盖：fixed。新增 `backend-go/internal/handler/p2_test.go`、`backend-go/internal/service/order_test.go`、`settings_validate_test.go`、`errors_test.go`、`backend-go/internal/util/image_test.go`、`safehttp_test.go`、`advanced_crypto_test.go`，覆盖订单快照/幂等、设置脱敏、上传校验、SSRF、TOTP、删除级联等。

## Low 逐项状态

- L-1 `resolveCardKey` 16 字符回退：fixed。`backend-go/internal/handler/cards.go:133-157` 删除明文回退，Deobfuscate 失败直接 400。
- L-2 DER 解析：fixed。`backend-go/internal/util/advanced_crypto.go:200-225` 改用 encoding/asn1 严格解析，拒绝 trailing/truncated/empty；新增 `advanced_crypto_test.go`。
- L-3 部署文档：fixed。`deployment/nginx.conf` 注释改为 Go/Gin；`deployment/README.md` 改为 `go build ./cmd/server` + 环境变量启动。
- L-4 JWT TTL 设置：fixed。`backend-go/cmd/server/main.go:36-58` 读取 settings `jwt_access_ttl_min`/`jwt_refresh_ttl_min`，正整数优先，env 兜底。
- L-5 LegacyQuery：fixed（明确未实现）。`backend-go/internal/handler/legacy.go` 返回 HTTP 501 / 未实现 JSON，不再固定 code:0。
- L-6 用户 TOTP：fixed（明确未实现）。用户 TOTP 路由返回 501，管理员 TOTP 完整可用，避免死路。
- L-7 PaymentReturn：fixed。`backend-go/internal/handler/system.go` 根据 `HandleNotify` 结果跳 `payment=pending` 或 `payment=success`。
- L-8 PaymentPay：fixed。`backend-go/internal/handler/system.go` 要求登录、订单归属本人、状态 pending。
- L-9 支付 pid/trade_no：fixed。`backend-go/internal/service/payment.go` `HandleNotify` 要求 trade_no 非空，pid（提供时）必须等于配置 epay_pid；金额与订单比对。
- L-10 notifyCardConsumed：fixed。`backend-go/internal/model/models.go` Card 增加 `OrderNo`，订单发卡时写入；`backend-go/internal/service/card.go:856-870` 按 `order_no` 点查，旧卡无订单号时跳过通知，避免 `LIKE '%cardKey%'` 全表扫描。
- L-11 mysqldump 密码：fixed。`backend-go/internal/service/maintenance.go:126-190` 使用 0600 临时 defaults-extra-file，`defer os.Remove`，不再使用 `-p<password>` 参数。
- L-12 邮箱目标校验：fixed。`backend-go/internal/service/email.go:51-63` `sendWithConfig` 使用 `validEmail` 严格校验收件人，拒绝 CRLF/非法地址。
- L-13 标准卡熵：fixed。`backend-go/internal/service/card.go:94-110` 使用 `util.RandomHex(16)` 生成 32 hex（128-bit）；`integration_test.go:191` 断言同步。
- L-14 VerifyPassword：fixed（兼容保留）。`backend-go/internal/util/crypto.go:24-38` 对非 bcrypt 旧数据使用 `subtle.ConstantTimeCompare`，新密码始终 bcrypt。
- L-15 README `_reference`：fixed。根 `README.md` 已删除不存在的 `_reference` 引用，改为说明原源码未随仓库分发。

## P2 后续注意

- `databaes/kami.sql` / `kami_mysql56.sql` 与模型列已核对无缺失；生产仍建议开启一次 `RUN_MIGRATIONS` 或执行版本化迁移，避免旧库缺列。
- 旧高级卡密与旧 pending 订单的兼容处理沿用 P0/P1 记录。
