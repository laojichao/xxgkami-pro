# 审查报告：PHP/Java 卡密系统迁移到 Go

## 一、审查范围与限制

- 审查对象：`D:\WorkSpace\IdeaProjects\xxgkami`，重点为 `backend-go`、数据库脚本、部署文件和前端 API 契约。
- Go 后端：Gin、GORM、SQLite/MySQL；约 52 个 Go 文件、9461 行。
- 迁移提交：`7b9088d`（PHP/Java 卡密系统迁移到 Go）。
- 当前工作区没有 `_reference/src-php`、`_reference/src-pro`，只有 `README-pro-original.md`，因此无法逐行对照原 PHP/Java 实现；本报告基于实际 Go 代码、路由、SQL、部署文件和前端契约。
- README 已声明的产品边界不作为 bug 重复报告：插件为 HTTP webhook、区块链为本地 SHA-256 链、多租户未强制隔离、前端 i18n 未实现、PWA/miniapp、SMTP 生产必需、AI 本地默认。但这些边界实现中的 SSRF、OAuth CSRF 等安全漏洞仍会报告。
- 本次审查只读，未修改项目源码；本报告是唯一新增文件。

## 二、实测结果

在 `D:\WorkSpace\IdeaProjects\xxgkami\backend-go` 实际执行：

| 命令 | 结果 |
|---|---|
| `go build ./...` | exit 0 |
| `go vet ./...` | exit 0，无告警 |
| `go test ./...` | 全部通过；仅 `internal/handler` 有测试，约 17.7s，其余包均为 `[no test files]` |

构建和静态检查通过，不等于业务正确。核心 service 层（订单、支付、卡密并发、认证、advanced 加密）基本没有测试覆盖，现有测试也没有覆盖本报告中的并发、越权和幂等场景。

## 三、总体结论

**结论：不建议直接上线。** 当前代码适合作为迁移后的功能基线，但存在 4 个阻断级问题，会直接影响管理员身份、订单金额和发卡数量；此外还有多项高风险的并发双花、越权、默认凭据和敏感信息泄露问题。

主要风险：

1. **默认部署凭据**：JWT 密钥、默认管理员、MySQL root 密码、k8s Secret 都带有仓库可见的默认值或占位值。
2. **资金/发卡完整性**：订单规格可被客户端篡改；支付回调并发可重复发卡；卡密次数扣减不是原子操作。
3. **认证与授权**：TOTP 可被全局开关绕过；邮箱验证码可爆破；legacy 接口绕过新接口的设备/API Key 限制；OAuth state 未校验。
4. **敏感数据暴露**：公开 settings 接口漏掉实际密钥键；advanced 卡密明文入库；SQL 脚本包含 token/卡密样本；管理员接口集中返回 API Key 和 refresh token。

## 四、Critical（阻断上线）

### C-1 默认 JWT 密钥可伪造管理员身份

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\config\config.go:69`；`D:\WorkSpace\IdeaProjects\xxgkami\Dockerfile:30`；`D:\WorkSpace\IdeaProjects\xxgkami\docker-compose.yml:29`；`D:\WorkSpace\IdeaProjects\xxgkami\deployment\k8s.yaml:14`
- **问题**：`JWT_SECRET` 在未设置环境变量时使用仓库中硬编码的默认值；Dockerfile 只注入 `PORT/CONTEXT_PATH/DB_DRIVER/GIN_MODE`，不注入 `JWT_SECRET`；compose 和 k8s 也提供弱默认/占位值。`util/jwt.go:53-79` 的 Parse 只校验 HMAC 和 exp，不校验 iss、nbf、jti 或 header alg。
- **触发**：攻击者从仓库取得默认密钥，自行签发 `role=super_admin` 的 HS256 token，直接访问 `/api/admin/*`、`/api/settings/save`、`/api/cards/admin/*` 等管理员路由。
- **影响**：完整管理员权限，等同于后台接管。
- **修复**：删除默认值，启动时若 `JWT_SECRET` 为空或长度不足则 fail-fast；Dockerfile/compose/k8s 强制从 Secret 注入；轮换所有历史 token；Parse 增加 iss、nbf、jti 校验和算法白名单。
- **补充**：`cmd/install/main.go:74-83` 会生成随机 `JWT_SECRET` 并写入 `.env`。如果严格使用安装器并设置自定义管理员，此问题可缓解；但直接 `docker run`、`docker compose up` 或运行 `cmd/server` 不会经过安装器。

### C-2 默认管理员账号在空库时自动创建

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\store\store.go:56-60,161-168`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\config\config.go:83`
- **问题**：`Seed` 默认开启；当 `admins` 表为空时，自动创建用户名 `admin`、密码为代码中固定值的超级管理员，并把明文密码打印到日志。README 虽提示首次登录后修改，但默认部署仍然会创建该账号。
- **触发**：生产环境未执行安装器、未设置 `SEED=false`，或数据库被重置后直接启动服务。
- **影响**：任何知道默认值的人可直接登录后台；日志收集系统也会记录明文密码。
- **修复**：生产默认 `SEED=false`；移除固定密码，改为安装时生成一次性随机密码或强制初始化向导；首次登录强制改密；禁止日志打印密码。

### C-3 订单规格可被客户端篡改，低价购买高价值卡密

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\order.go:42-43,153-170`
- **问题**：`PricingID > 0` 时，服务端只覆盖了 `CardType`，并在局部变量中计算 `duration/totalCount`；但客户端传入的非空 `CardSpec` 会原样进入订单。`CompleteOrder` 并不使用下单时计算的规格，而是重新 `parseSpecValue(order.CardSpec)`。
- **触发**：选择 0.01 元/7 天的规格下单，同时提交 `CardSpec: "3650"`（或类似数字字符串）；支付成功后回调触发 `CompleteOrder`，按 `3650` 天生成卡密。
- **影响**：价格与交付规格分离，可直接低价获取长期/高次数卡密；属于资金损失和业务欺诈。
- **修复**：订单落库时保存服务端计算的 `duration/total_count` 快照；`CompleteOrder` 只使用快照，不再解析客户端 `CardSpec`；`CardSpec` 仅作为展示字段，且由 pricing 覆盖或忽略客户端值；增加订单金额/规格一致性校验。

### C-4 支付回调并发可重复发卡

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\order.go:153-187`
- **问题**：`CompleteOrder` 先读取订单并判断 `order.Status != "pending"`，然后生成卡密，最后更新订单状态；整个过程没有事务、条件更新或行锁。两个并发且签名合法的回调（包括支付平台重试、攻击者重放）都可能同时读到 `pending`。
- **触发**：对同一 `order_no` 并发发送两次合法 notify；或支付平台重复通知。
- **影响**：同一订单生成两批卡密，造成免费重复发卡和资金损失。
- **修复**：使用条件更新抢占订单，例如 `UPDATE orders SET status='processing' WHERE order_no=? AND status='pending'`，仅 `RowsAffected=1` 的请求继续；在同一个数据库事务内完成发卡和状态更新；以支付平台 `trade_no` 建唯一索引作为幂等键；重复回调直接返回成功但不发卡。

## 五、High（高优先级）

### H-1 匿名 settings 接口泄露实际密钥

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\settings.go:11-23`；路由 `D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\handler.go:211-216`
- **问题**：公开 `GET /api/settings/all` 对非管理员只删除 `smtp_password`、`epay_key`、`oauth_appkey`、`api_key`、`wechat_appsecret`。实际使用的密钥键是 `wechat_secret`（`service/wechat.go:51,103,150`）、`ai_api_key`（`service/ai.go:61`），以及 `bind_token:<userID>`（`service/auth.go:462`）；`SettingsService.All()` 返回整张 settings 表。
- **触发**：匿名请求 `/api/settings/all`，在已配置微信/AI/绑定 token 的实例上直接读取这些值。
- **影响**：微信 AppSecret、AI API Key、绑定 token 泄露；还可枚举 SMTP 服务器、邮箱、epay pid、oauth appid 等配置。
- **修复**：改为公开字段白名单，只返回站点名称、Logo、公告等展示项；密钥类配置单独表/加密存储，永不通过公共接口返回；`bind_token` 不应放在 settings 表，改用带过期时间且只存哈希的专用表。

### H-2 Advanced 卡密完整明文入库，at-rest 加密失效

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:108`；相关 `card.go:84-131`
- **问题**：`createAdvancedCards` 在 `Card.CardKey` 中直接保存完整 advanced cardKey，同时 `CardCipher` 保存密文；虽然卡密本身有 AES-GCM/ECDSA 保护，但数据库里同时存在可直接使用的明文 bearer key。
- **触发**：数据库备份、SQL 注入、只读账号泄露、云数据库快照泄露。
- **影响**：所有 advanced 卡密可直接被复制使用，at-rest 加密和签名机制失去意义。
- **修复**：`Card.CardKey` 只保存哈希或掩码；完整卡密只在生成时返回一次；如需后台展示，使用可审计的加密字段并限制解密权限；`CardCipher` 的 salt 改为每卡随机。

### H-3 跨用户同机续期可泄露他人卡密（IDOR）

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:290-316,318-346`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\cards.go:159-189`
- **问题**：`findStackAnchor` 只按 `machine_code = ? AND card_type = 'time' AND status = 1 AND id <> ?` 查找，没有按用户、API Key 或租户过滤；`extendAnchor` 成功后返回 anchor 卡，`UseCard` handler 又把完整 `card`（含 `card_key`）返回给调用者。
- **触发**：攻击者持有一张未使用的可叠加时间卡，传入受害者的 `machine_code`；若该机器上存在其他用户的活跃时间卡，即可续期并拿到对方卡密。
- **影响**：跨用户卡密泄露、余额/时长被占用，属于 IDOR。
- **修复**：锚点查询增加 `user_id`、`api_key_id`、`tenant_id` 约束；续期响应只返回本次操作结果，不返回 anchor 完整对象/卡密；对同机续期做归属校验。

### H-4 公开下单接口信任客户端 userId，并在关闭支付时免费发卡

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\orders.go:16-21`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\order.go:72-93`
- **问题**：仅当 `req.UserID == 0` 时才填充当前登录用户，否则完全信任 body 的 `userId`；`Username` 也只在该字段为空时取 claim。`payment_enabled=false` 时，`CreateOrder` 会立即生成卡密并把 `card_keys` 放进响应。`quantity` 没有单独上限，`CreateCards` 允许最多 1000 张 advanced 卡。
- **触发**：未登录或普通用户提交任意 `userId` 下单；若站点关闭支付，直接获得卡密；若开启支付但未配置 epay，订单会失败，不会发卡。1000 张 advanced 卡会触发大量 Argon2 计算。
- **影响**：任意用户归属伪造、免费发卡、CPU/内存消耗型 DoS。
- **修复**：非管理员一律使用当前登录用户，忽略 body 中的 userId/username；免费/手工发卡只允许管理员接口；quantity 增加业务上限（如 1-10）；对下单和发卡做速率限制与异步队列。

### H-5 TOTP 实际可被全局开关绕过

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\auth.go:48`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\store\store.go:139`
- **问题**：管理员登录只有在 `settings["authenticatorLogin"] == "true"` 且 `admin.TotpEnabled` 时才校验 TOTP；默认 seed 把 `authenticatorLogin` 设为 `false`。
- **触发**：管理员在个人资料中启用了 TOTP，但全局 `authenticatorLogin` 仍为 false；此时仅凭密码即可登录。
- **影响**：2FA 形同虚设，密码泄露即后台接管。
- **修复**：只要 `admin.TotpEnabled` 为 true 就必须校验 TOTP，全局开关只用于“是否允许启用 TOTP”，不能作为是否强制校验的条件；恢复码流程同样强制校验。

### H-6 邮箱验证码使用 math/rand 且无尝试次数上限

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\auth.go:221,242-252`
- **问题**：6 位验证码使用 `rand.New(rand.NewSource(time.Now().UnixNano())).Intn(1000000)`，不是 CSPRNG；验证码明文存 5 分钟；`verifyCode` 没有失败次数计数、锁定或一次性消费保护。
- **触发**：攻击者结合可伪造的 `ClientIP()`（见 H-11）绕过按 IP 限流，对 `reset-password`、`register`、`totp_recovery` 等接口暴力尝试 6 位码。
- **影响**：任意邮箱注册、密码重置、TOTP 恢复码绕过。
- **修复**：使用 `crypto/rand`；只存验证码哈希；每个邮箱+场景增加尝试次数上限和锁定；验证成功立即删除；发送与校验都按账号和真实 IP 双重限流。

### H-7 卡密次数扣减非原子，跨副本可双花

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:272-277,430-443`
- **问题**：`cardUseMu` 只是进程内互斥（`card.go:25`），注释却声称多副本靠数据库约束；`useCountCard` 采用 `newRemain := card.RemainingCount - 1` 后无条件 `Updates`，没有 `WHERE remaining_count > 0` 条件更新。`useAdvancedCard` 的 `CardStatus.RemainCount` 扣减和 `Card` 行更新也是两次独立写入。
- **触发**：k8s `replicas: 2`（`deployment/k8s.yaml:34`）或任意多实例部署下，对同一张卡并发使用最后几次。
- **影响**：同一张卡可被多扣/少扣，最后次数可被多个请求同时消费，造成双花。
- **修复**：改为原子条件更新：`UPDATE cards SET remaining_count = remaining_count - 1 WHERE id=? AND remaining_count > 0`，检查 `RowsAffected`；`CardStatus` 与 `Card` 更新放入同一事务；多副本使用数据库行锁或分布式锁，删除错误的进程内锁假设。

### H-8 同机续期无事务，失败可重复免费续期

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:318-346`
- **问题**：`extendAnchor` 先更新 anchor 的过期时间（约 325 行），再更新被消费卡的状态为 4（约 329-334 行），没有事务；第二步失败时，被消费卡仍可再次使用。
- **触发**：数据库短暂故障、唯一键冲突或进程崩溃发生在两次更新之间。
- **影响**：同一张卡可重复续期，造成时长/次数损失。
- **修复**：把 anchor 过期更新、consumed 状态更新、使用记录写入放在同一事务；对 consumed 状态做条件更新并检查影响行数。

### H-9 Legacy 验证接口绕过新接口的 API Key、设备和机器限制

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\legacy.go:49,103-160`
- **问题**：`LegacyVerify` 只校验 API Key 的 `status=1`，但不检查 `Card.APIKeyID` 的专属归属，不调用 `assertMachineSpecAllows/recordMachineSpec`，不检查 `RequireMachineCode`，只按 `device_id` 绑定；次数扣减也是 read-modify-write。
- **触发**：持有任意有效 API Key 的调用方，使用其他 API Key 的专属卡，或使用未绑定 machine_code 的 legacy 接口绕过设备限制。
- **影响**：API Key 隔离、设备绑定、同机同规格一次限制全部失效。
- **修复**：legacy 入口复用统一 `CardService.UseCard` 核心逻辑，或在 legacy 中补齐 APIKeyID 归属、machine_code、RequireMachineCode、machine-spec 和原子扣减检查；`LegacyQuery` 要么实现真实查询，要么返回 404/未实现，不能固定返回成功。

### H-10 OAuth state 未保存、未校验，存在登录/绑定 CSRF

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\oauth.go:45-120`
- **问题**：`GetLoginURL` 生成 `state` 并传给第三方，但没有保存；`HandleCallback(providerType, code)` 根本不接收/校验 `state`。
- **触发**：攻击者诱导受害者访问攻击者构造的 callback URL，把受害者登录到攻击者账号，或把攻击者的社交账号绑定到受害者账号。
- **影响**：账户接管/错误绑定。
- **修复**：state 存入短期服务端会话或 Redis，callback 必须比对且一次性消费；绑定场景还要绑定当前用户 ID；state 使用 CSPRNG。

### H-11 未配置可信代理，ClientIP/限流可伪造；HTTP Server 缺少超时

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\cmd\server\main.go:87`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\middleware\middleware.go:92-120`
- **问题**：Gin 默认信任所有代理的 `X-Forwarded-For`，代码没有 `SetTrustedProxies`；RateLimit 以 `c.ClientIP()` 为 key。HTTP Server 只有 `ReadHeaderTimeout: 10s`，没有 Read/Write/Idle timeout，也没有全局 body 大小限制。
- **触发**：攻击者为每个请求伪造不同 `X-Forwarded-For`，绕过登录、验证码、下单、卡密验证的 IP 限流；慢请求可占用连接。
- **影响**：暴力破解、验证码爆破、发卡 DoS 的限流全部失效；审计 IP 也不可信。
- **修复**：启动时 `SetTrustedProxies` 只信任入口代理网段；从可信代理头取真实 IP；配置 Read/Write/Idle timeout 和 `MaxBytesReader`；限流同时按账号维度。

### H-12 仓库 SQL 包含 token/卡密样本，存在凭据泄漏

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\databaes\kami.sql:42,180-185`；`D:\WorkSpace\IdeaProjects\xxgkami\databaes\kami_mysql56.sql:88,208-209`
- **问题**：SQL 脚本包含管理员 bcrypt 哈希及 `access_token`/`refresh_token` 明文样本，还包含完整 advanced 卡密样本和明文示例 API Key。
- **触发**：仓库被共享、公开或泄露；导入生产时这些数据成为真实凭据/卡密。
- **影响**：后台会话、API Key、卡密可能被直接复用；即使只是演示数据，也会形成危险的迁移习惯。
- **修复**：从仓库移除带数据的 dump，只保留结构；若这些值曾用于任何生产/预发环境，立即轮换 token、API Key 和卡密；增加 secret 扫描。

### H-13 Kubernetes 多副本使用 RWO keys 卷，密钥可能不一致

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\deployment\k8s.yaml:34,92,103`
- **问题**：`replicas: 2` + HPA，`uploads`/`keys` PVC 使用 `ReadWriteOnce`。不同节点上的 Pod 不能共享同一 RWO 卷；每个 Pod 可能各自生成 AES key、ECDSA key 和 pepper。
- **触发**：多节点调度后，Pod A 生成的 advanced 卡密在 Pod B 上签名验证/解密失败；上传文件也不一致。
- **影响**：卡密随机不可用、文件 404、用户体验和数据一致性受损。
- **修复**：keys 使用 RWX 共享存储或独立密钥服务；或用 initContainer 从 Secret 生成一次共享密钥；在未解决前把副本数固定为 1；生产设置 `SEED=false`。

### H-14 默认数据库 root 凭据

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\config\config.go:68`；`D:\WorkSpace\IdeaProjects\xxgkami\docker-compose.yml:6,28`
- **问题**：默认 DSN 为 `root:password@tcp(127.0.0.1:3306)/kami...`，compose 的 MySQL root 密码默认 `xxgkami_change_me`，应用直接用 root 连接。
- **触发**：默认部署或 compose 未改环境变量。
- **影响**：数据库暴露即完全控制；应用被攻破时也拥有过高权限。
- **修复**：删除默认 DSN 和默认 root 密码；创建最小权限应用账号；强制从 Secret 注入；启动时校验非默认值。

## 六、Medium（中优先级）

### M-1 Refresh token 不轮换，Logout/RevokeSession 不能真正撤销

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\auth.go:122-151,501-509`
- **问题**：Refresh 校验 `type=refresh` 和 DB 中的 token 后，返回同一个 refresh token，没有轮换；Logout 只清 DB token，已签发的 access token 仍然有效；`RevokeSession` 只删除 `user_sessions` 行，不清 `users.refresh_token`。`/auth/sessions` 和 `/admin/sessions` 还会把 refresh JWT 放进 JSON。
- **影响**：refresh token 被窃取后可重放 7 天；用户“退出登录/撤销会话”后仍能继续访问；管理员可读取用户 refresh token。
- **修复**：每次 refresh 轮换并作废旧 token；引入 jti/黑名单或短期 access token；RevokeSession 同时清 users.refresh_token；接口不返回完整 session token。

### M-2 UserSession 字段长度不足，会话写入实际失败

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\model\models.go:223`；`D:\WorkSpace\IdeaProjects\xxgkami\databaes\kami.sql:443-454`；`D:\WorkSpace\IdeaProjects\xxgkami\databaes\kami_mysql56.sql:471-485`
- **问题**：模型 `SessionToken` 为 `size:128`，SQL 为 `varchar(64)`，而实际 HS256 refresh JWT 通常 200 字符以上；`LoginUser` 又忽略了 `UserSession.Create` 的错误（`auth.go:95-99`）。
- **影响**：MySQL 严格模式下会话行插入失败，用户会话管理为空；登录表面成功但会话列表/撤销功能不可用。
- **修复**：字段改为 `varchar(512)` 或 `TEXT`；同步修改 SQL 脚本；检查 Create 错误并记录日志；不要把完整 JWT 作为会话主键。

### M-3 订单号使用 math/rand，同秒冲突且可能留下孤儿卡

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\order.go:60,72-93`
- **问题**：订单号为 `ORD + 秒级时间 + rand.Intn(1000)`，同一秒只有 1000 个值，唯一索引冲突概率不可忽略；支付关闭路径先生成卡密再更新订单，更新失败会留下已生成但未关联的卡。
- **影响**：下单失败；孤儿卡造成库存/财务不一致。
- **修复**：使用 UUID/ULID 或数据库序列；发卡和订单更新放在同一事务，失败回滚/补偿。

### M-4 管理员更新卡密无上下限校验

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:611-615`
- **问题**：`AdminUpdateCard` 接受任意整数 `duration/total_count/remaining_count`，包括负数和超大值，没有业务上限。
- **影响**：管理员误操作或后台账号被攻破时，可制造负次数、超长有效期或巨大库存。
- **修复**：增加范围校验（duration > 0 且不超过业务上限；remaining_count 在 0..total_count 之间；total_count > 0），并对 advanced 卡同步校验 `CardStatus`。

### M-5 管理员接口集中暴露 API Key 和 refresh token

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\admin.go:59-67,167-177`
- **问题**：`ApiKeyList` 直接返回 `APIKey/KeyValue` 明文；`AllSessions` 返回全部 `UserSession`，包含 refresh JWT、IP、UA。管理员路由本身有 `RequireRole`，但凭据集中展示放大了后台账号泄露的影响。
- **影响**：管理员 token 一旦泄露，攻击者可批量接管商户 API Key 和用户会话。
- **修复**：列表只返回掩码；完整 secret 只在创建时返回一次；会话列表不返回 token；增加二次确认和审计。

### M-6 插件、AI、Webhook 目标 URL 可指向内网（SSRF）

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\plugin.go:95-120`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\ai.go:56-90`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\webhook.go:31-90`
- **问题**：插件 `EntryURL`、`ai_api_url`、API Key `WebhookConfig` 都允许任意 URL，服务端直接发起 HTTP POST；插件是 README 声明的 webhook 边界，但实现没有限制内网/元数据地址。
- **影响**：后台账号被攻破或恶意管理员可探测内网、访问云元数据、向内部服务发请求。
- **修复**：URL 白名单/域名 allowlist；解析后拒绝私有 IP、link-local、metadata 地址；禁止重定向到内网；出站代理统一管控。

### M-7 公开在线用户接口可伪造身份、泄露 IP，map 无上限

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\system.go:61-99`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\online.go:20`；路由 `handler.go:263-270`
- **问题**：`OnlineLogin/Heartbeat/List` 全公开，客户端可任意传 `userId/username`；`OnlineList` 返回 username、sessionID、IP；在线 map 没有容量/TTL 上限。
- **影响**：伪造在线状态、隐私泄露、内存 DoS。
- **修复**：在线状态与登录会话绑定；限制每个用户/IP 的条目数；设置 TTL 清理；列表接口鉴权或脱敏。

### M-8 公开卡密查询/解绑暴露机器信息

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:816-883`
- **问题**：`QueryCard`、`PublicMachineBindStatus` 向任何持卡密者返回 `machine_code/device_id`；`PublicUnbindMachine` 仅凭卡密和 `AllowSelfUnbind` 即可解绑。
- **影响**：卡密持有者可获取设备标识、恶意解绑；若卡密在聊天/日志中泄露，影响扩大。
- **修复**：查询结果脱敏；解绑要求登录、二次验证或绑定邮箱验证码；对解绑做审计和频率限制。

### M-9 上传只校验扩展名，不校验 MIME/内容

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\user.go:55-92`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\content.go:193-224`
- **问题**：头像 2MB、后台图片 5MB，均只按扩展名白名单（jpg/jpeg/png/gif/webp），没有 MIME sniff、magic bytes 或图片解码校验；`SaveAvatar` 还保留旧文件不删除。
- **影响**：可上传 polyglot/HTML/SVG 内容，配合静态目录造成存储型 XSS 或内容欺骗。
- **修复**：读取 magic bytes 并实际解码图片；重新编码后存储；随机文件名；响应设置 `Content-Type` 和 `X-Content-Type-Options: nosniff`；删除旧文件。

### M-10 SaveSettings 无白名单，TestEmail 可覆盖 SMTP 配置

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\settings.go:25-64`
- **问题**：管理员可写入任意 setting key/value，包括 `authenticatorLogin`、`payment_enabled`、SMTP 主机等；`TestEmail` 还允许请求体覆盖 SMTP 配置。
- **影响**：管理员误操作可关闭 2FA/支付或破坏配置；恶意管理员可利用 SMTP 配置做内网探测/发信。
- **修复**：按配置项定义 schema/类型/范围；敏感项单独权限；SMTP 主机 allowlist；所有修改写审计日志。

### M-11 删除用户/卡密缺少级联清理

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\user.go:238-245`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:699-715`
- **问题**：删除用户只删 sessions/user_api_keys/social_users，不处理 cards/orders；删除卡密不清理 `orders.card_keys` 引用。
- **影响**：已删除用户的卡密仍可使用；订单历史引用失效卡密；数据一致性差。
- **修复**：删除用户时事务内禁用/转移其卡密和订单；删除卡密时清理或标记订单引用；优先软删除保留审计。

### M-12 SQL 脚本与 GORM 模型漂移，依赖 AutoMigrate 才能运行

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\databaes\kami.sql`、`D:\WorkSpace\IdeaProjects\xxgkami\databaes\kami_mysql56.sql`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\store\store.go:50-55,82`
- **问题**：两个 SQL 脚本缺少 `plugins`、`blockchain_blocks`、`tenants`、`oauth_clients`、`api_request_logs`，旧表缺 `role/tenant_id/status`、`require_machine_code`、`machine_spec_once_config`、`machine_code`、`stack_time_if_same_machine`、`allow_self_unbind`、`merged_into_card_id` 等列；`users.email NOT NULL` 与 `CreateUser` 空邮箱 `Omit("email")` 冲突；`store.go:82` 固定 `utf8mb4_0900_ai_ci`，MySQL 5.6 不支持。
- **影响**：关闭 `RUN_MIGRATIONS` 时查询失败；直接导入 SQL 后功能不完整；MySQL 5.6 部署建库失败；空邮箱创建用户报 “Field 'email' doesn't have a default value”。
- **修复**：把 SQL 脚本升级到与当前模型一致；引入版本化 migration，不依赖 AutoMigrate 作为生产迁移；`email` 允许 NULL 或默认空串并调整唯一索引；按 MySQL 版本选择 collation。

### M-13 User.Email 唯一索引与空值冲突

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\model\models.go:27`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\user.go:183-185`
- **问题**：`Email` 有唯一索引但可为空；代码在空邮箱时 `Omit("email")`，MySQL 严格模式插入失败，SQLite 下多个 NULL 可共存但空字符串会冲突。
- **修复**：使用 `*string` 或 `sql.NullString`，空值统一为 NULL；或使用部分唯一索引；创建用户时生成占位邮箱需谨慎。

### M-14 默认 payment_enabled=true 但 epay_key 为空，支付开箱不可用

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\store\store.go:135-136`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\payment.go:26-61`
- **问题**：seed 打开支付开关，但 `epay_key` 为空；`CreatePaymentURL` 要求 key 非空，必然返回“支付系统未配置”。
- **影响**：新安装用户下单即失败；订单可能被标记 failed，形成无效订单。
- **修复**：只有支付配置完整时才把 `payment_enabled` 设为 true；提供安装向导/健康检查；未配置时前端隐藏支付入口。

### M-15 Advanced 卡批量生成有 CPU/内存放大

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\util\advanced_crypto.go:112-114`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\order.go:72-93`
- **问题**：每张 advanced 卡执行 Argon2id（3 iterations、65536 KiB、parallelism 1、32B），单次约 64MiB 内存和多轮 CPU；`CreateOrder` 在支付关闭时最多可一次生成 1000 张，公开接口可触发。
- **影响**：CPU/内存耗尽，正常下单和验证被拖慢。
- **修复**：业务上限降到合理数量；发卡改为异步队列并限并发；对高级卡生成做独立速率限制；评估是否需要对每张卡使用如此高的 Argon2 参数。

### M-16 CustomUse 从任意字段猜 API Key，可能返回卡密

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\openapi.go:80-183`
- **问题**：CustomUse 从 query/body 中寻找长度 ≥10 的值作为 API Key，虽然最终 `UseCard` 会检查 API Key 状态，但入口不明确；响应映射可能返回配置的 `card_key`。
- **影响**：密钥处理不清晰，若配置不当会把卡密回显给调用方；错误分类依赖中文字符串匹配，容易误判。
- **修复**：只接受 `X-API-KEY` 或路径参数；显式校验状态；响应字段白名单；错误码改为结构化错误类型。

### M-17 TOTP 初始化/关闭流程缺少二次验证

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\auth.go:410-455`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\auth.go:173-225`
- **问题**：`TotpSetup` 先存 secret 再验证；`TotpDisable` 只要求 access token，不要求密码或 TOTP；用户侧 `TotpEnable` 直接返回“用户暂不支持 TOTP”，功能死路。
- **影响**：token 被窃取后可关闭 2FA；用户 TOTP 功能与前端/服务不一致。
- **修复**：先验证一次 TOTP 再持久化 secret；关闭 TOTP 要求密码或恢复码；明确是否支持用户 TOTP，不支持则移除相关路由和 UI。

### M-18 微信登录未校验开关/用户状态，错误被忽略

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\wechat.go:103-125,127-154`
- **问题**：登录只查 appid/secret，不检查 `wechat_login_enabled`；不检查用户 `Status`；`loginResult` 忽略 JWT 错误，`LoginCount` 用旧值 +1。
- **影响**：关闭微信登录后仍可登录；被封禁用户可能通过微信登录；token 生成失败时返回空 token。
- **修复**：检查开关和用户状态；处理 JWT 错误；使用数据库表达式 `login_count = login_count + 1`。

### M-19 测试覆盖不足

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go`（仅 `internal/handler` 有测试）
- **问题**：52 个 Go 文件、约 9461 行，核心 service（支付、订单、卡密并发、认证、加密）没有测试；现有测试也未覆盖上述并发/越权场景。
- **影响**：构建通过不能证明迁移正确，回归风险高。
- **修复**：为订单幂等、卡密扣减、续期事务、JWT/TOTP、advanced 加密解析、权限中间件补单元测试和集成测试；引入 race detector 和并发测试。

## 七、Low（低优先级/加固项）

### L-1 resolveCardKey 的 16 字符原文回退

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\cards.go:151-153`
- **问题**：API Key 开启 `EnableCardEncryption` 且 Deobfuscate 失败时，任意 16 字符 key 被当作原文接受，绕过“必须加密传输”的要求。
- **影响**：属于传输层混淆绕过；持卡人本就知道 key，风险较低。
- **修复**：失败即拒绝，不做长度回退。

### L-2 Advanced DER 解码不严格

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\util\advanced_crypto.go:199-225`
- **问题**：解码忽略多字节长度和尾随字节；P-384 的 r/s ≤48 字节，当前可用，但解析器不够通用。
- **修复**：使用标准 ASN.1 解析并拒绝多余数据。

### L-3 部署文档仍是 Java/Maven 说明

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\deployment\nginx.conf:23,41`；`D:\WorkSpace\IdeaProjects\xxgkami\deployment\README.md:11-15,37`
- **问题**：仍出现 `mvn clean package`、`java -jar backend-0.0.1-SNAPSHOT.jar`、`application.properties`、`/path/to/your/backend/uploads`。
- **影响**：迁移遗留，运维按文档部署会失败。
- **修复**：按 Go 构建/运行方式和实际静态目录更新。

### L-4 jwt_access_ttl_min/jwt_refresh_ttl_min 设置不生效

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\store\store.go:142`；`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\config\config.go:71-72`
- **问题**：只 seed 了设置项，代码实际读 `ACCESS_TTL_MIN`/`REFRESH_TTL_MIN` 环境变量。
- **修复**：统一配置来源或删除无效设置。

### L-5 LegacyQuery 是固定 stub

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\legacy.go:209-212`
- **问题**：永远返回 `{code:0,message:"ok",data:{}}`。
- **影响**：若 PHP 旧接口有真实查询语义，这是迁移不完整。
- **修复**：实现真实查询或明确返回未实现。

### L-6 用户 TOTP 功能死路

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\auth.go:433-448`
- **问题**：对非管理员返回“用户暂不支持 TOTP”，但 `TotpSetup` 又允许用户初始化。
- **修复**：统一产品行为，移除无效路由/UI 或实现用户 TOTP。

### L-7 PaymentReturn 无条件跳成功页

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\system.go:237-249`
- **问题**：忽略 `HandleNotify` 错误，直接 302 到 `/#/user?payment=success`。
- **影响**：用户可能看到成功但实际未发卡。
- **修复**：按订单真实状态跳转。

### L-8 PaymentPay 无归属/状态校验

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\handler\system.go:159-176`
- **问题**：可按任意 `orderNo` 生成支付 URL。
- **修复**：要求登录并校验订单归属、pending 状态。

### L-9 支付回调未校验 pid/trade_no

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\payment.go:93-120`
- **问题**：未校验商户号、支付单号唯一性；`money` 参数为空时跳过金额校验。
- **修复**：校验 pid、以 trade_no 做幂等唯一键；金额字段缺失直接拒绝。

### L-10 notifyCardConsumed 使用 LIKE "%cardKey%" 查订单

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:569`
- **问题**：参数化避免了 SQL 注入，但全表扫描且可能误匹配。
- **修复**：订单与卡密建立关联表或精确匹配。

### L-11 maintenance 备份命令把密码放在进程参数

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\maintenance.go:126-149`
- **问题**：使用 `mysqldump -p<password>`，同机用户可通过进程列表看到密码。
- **修复**：使用临时 defaults-extra-file 或环境变量。

### L-12 邮箱通知目标未校验

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\email.go:46-63`
- **问题**：直接拼 `To:`，公开订单可触发向任意邮箱发通知。
- **影响**：Go `net/smtp` 对 CRLF 有一定防护，但仍可被用于邮件骚扰。
- **修复**：校验邮箱格式、限制每单/每 IP 发送频率。

### L-13 标准卡 key 只有 64-bit 熵

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\service\card.go:65`
- **问题**：取 UUID 去横线后的前 16 个十六进制字符，只有 64-bit。
- **影响**：在线限流下难以暴力，但作为 bearer 凭据偏弱。
- **修复**：至少 128-bit。

### L-14 VerifyPassword 对非 bcrypt 存储值按明文比较

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\backend-go\internal\util\crypto.go:26-34`
- **问题**：任何非 `$2` 前缀的存储值都按明文 `return plain == stored` 比较。
- **影响**：README 已声明兼容旧明文密码，因此不算迁移 bug，但仍是残余风险。
- **修复**：迁移完成后强制所有密码重新哈希并删除明文比较分支。

### L-15 README 引用不存在的 _reference 目录

- **位置**：`D:\WorkSpace\IdeaProjects\xxgkami\README.md`
- **问题**：README 声称原 PHP 在 `_reference/src-php`、Java 在 `_reference/src-pro`，当前工作区没有该目录。
- **影响**：无法做逐行对照，迁移验收和后续审查缺少基准。
- **修复**：恢复参考代码或更新 README，避免误导。

## 八、已核对为正常或不需要重复报告的部分

- **路由注册基本完整**：`handler.go:97-299` 覆盖认证、卡密、订单、支付、设置、统计、插件、区块链、租户、OAuth Client、i18n、OpenAPI 等；未发现“handler 存在但路由完全漏注册”的致命问题。
- **管理员路由保护**：`/admin/*`、`/monitor/*`、`/stats/*`、`/cards/admin/*` 均有 `RequireRole(admin, super_admin)`；`/cards/user/:userId` 虽未加 `RequireRole`，但 handler 对非管理员强制使用自己的 ID（`handler/cards.go:111-123`），未发现直接 IDOR。
- **前端契约**：`src/services/api.js` 的路径与后端基本一致；`useCard` 发送 `{card_key, device_id, ip_address, machine_code}`，与 `model/dto.go` 的 `CardUseRequest` 和 `handler/cards.go:159-189` 兼容；未发现致命路径/字段不匹配。
- **密码哈希**：新密码使用 bcrypt `DefaultCost`（`util/crypto.go:19-22`），正确。
- **AES-GCM**：每次加密使用随机 12 字节 nonce（`util/advanced_crypto.go:117-132`），未发现 nonce 复用。
- **ECDSA**：P-384 + SHA-384，签名覆盖 `ivB64+"."+cipherB64`（`util/advanced_crypto.go:155-166,236-252`），基本正确。
- **公开设置过滤的意图正确**：确实删除了部分敏感键，只是漏了实际键名（见 H-1）。
- **README 已声明的边界不作为 bug 重复**：插件是 HTTP webhook、区块链是本地 SHA-256 链、多租户未强制隔离、前端 i18n 未实现、PWA/miniapp、SMTP 生产必需、AI 本地默认。这些是产品边界；但其中的 SSRF、OAuth CSRF、跨用户锚点等实现漏洞仍然报告。

## 九、迁移遗留问题与设计取舍的区分

### 更像迁移遗留/未完成的功能

- `deployment/nginx.conf`、`deployment/README.md` 仍是 Java/Maven 说明。
- `databaes/*.sql` 仍是旧结构，缺新表/新列，`user_sessions.session_token` 长度不足，`users.email NOT NULL` 与当前代码冲突。
- `LegacyQuery` 固定 stub；`LegacyVerify` 没有跟上新接口的设备/API Key 限制。
- 用户 TOTP 初始化与启用逻辑不一致。
- 默认 `payment_enabled=true` 但 `epay_key` 为空，属于初始化配置未跟进。
- `jwt_access_ttl_min` 等设置只 seed 不读取。
- README 引用的 `_reference` 目录不存在。

### 更像原有设计取舍，但实现仍需加固

- access token 无状态、短有效期：本身是 JWT 常见取舍；但 logout/改密后 60 分钟内仍有效，应通过 jti 黑名单或更短 TTL + refresh 轮换解决。
- 进程内 `cardUseMu`：单实例可用；k8s 多副本下不成立，注释声称数据库约束可保证是错误假设，属于实现缺陷。
- legacy 明文密码兼容：README 已声明，不是迁移回归；但应在迁移完成后清理。
- 插件 webhook、本地区块链、多租户不强制隔离：README 已声明；不按“未实现”重复报 bug，但插件/AI/Webhook 的 SSRF 和 OAuth state 缺失属于实现安全漏洞。
- 卡密加密传输（obfuscation）：本身不是强安全边界，`resolveCardKey` 回退会绕过要求，但持卡人已知 key，严重性有限。

## 十、修复优先级建议

### P0：上线前必须修复（1-3 天内）

1. **C-1/C-2/H-14**：移除默认 JWT 密钥、默认管理员、默认数据库 root 密码；生产强制 `SEED=false`，启动 fail-fast。
2. **C-3**：订单规格快照化，`CompleteOrder` 不再解析客户端 `CardSpec`。
3. **C-4**：支付回调改为条件更新 + 事务 + `trade_no` 唯一幂等键。
4. **H-1**：settings 公开接口改为白名单；迁移 `bind_token` 出 settings 表。
5. **H-3/H-7/H-8**：卡密锚点按用户隔离；次数扣减原子化；续期事务化。

### P1：上线前尽量修复（1-2 周）

1. **H-5/H-6**：TOTP 强制校验；验证码 CSPRNG + 尝试次数上限。
2. **H-9**：legacy 接口补齐 API Key 归属、machine_code、machine-spec 和原子扣减。
3. **H-10/H-11**：OAuth state 保存与校验；`SetTrustedProxies`、HTTP 超时、body 限制。
4. **H-2**：advanced 卡密不再明文入库。
5. **H-12/H-13**：清理 SQL 样本凭据；k8s 密钥共享方案或副本数降为 1。
6. **M-1/M-2**：refresh 轮换、会话撤销、修正 token 字段长度。

### P2：迭代加固（1 个月内）

1. **M-3 至 M-18**：订单号、管理员校验、API Key/session 脱敏、SSRF 出站限制、在线接口、上传 MIME、级联删除、SQL 迁移脚本、支付默认配置、Argon2 限流、CustomUse 契约、微信登录检查。
2. **Low 项**：DER 解析、部署文档、TTL 设置、LegacyQuery、用户 TOTP、备份密码、邮箱校验、64-bit 卡密熵。
3. **测试**：优先补订单幂等、卡密并发、支付验签、JWT/TOTP、advanced 加密的单元/集成测试，并开启 `-race`。

## 十一、最终判断

当前代码适合作为迁移后的功能基线，但**不适合直接暴露到生产**。先完成 P0 的默认凭据、订单规格、支付幂等和卡密并发修复，再考虑上线；P1 完成前不应开放真实支付和公网卡密验证。