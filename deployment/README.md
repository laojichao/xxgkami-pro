# 部署指南

## 1. 前端构建
在项目根目录运行：
```bash
npm run build
```
这会生成 `dist` 文件夹。将此文件夹上传到服务器（例如 `/www/wwwroot/kami.xxg-yyds.com/dist`）。

## 2. 后端构建
在 `backend-go` 目录运行：
```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o xxgkami-server ./cmd/server
```
将 `xxgkami-server` 可执行文件、`deployment/` 下的部署文件以及必要的运行目录（`keys/`、`uploads/`、`data/`）上传到服务器。生产环境必须显式设置 `JWT_SECRET`（至少 32 字符）与 `DB_DSN`（MySQL）等环境变量，可参考 `backend-go/.env.example`。

## 3. Nginx 配置 (解决 404 关键)
Go 后端在 `/api` 路径下注册路由。在 Nginx 配置中，`location /api` 的 `proxy_pass` **绝对不能**在末尾加 `/`。

**错误写法：**
```nginx
proxy_pass http://localhost:8080/;  # 会去掉 /api，导致后端收到 /auth... 从而报 404
```

**正确写法：**
```nginx
proxy_pass http://localhost:8080;   # 保留 /api，后端收到 /api/auth... 正常处理
```

请参考同目录下的 `nginx.conf` 文件进行配置。

## 4. 启动后端
在服务器上运行（示例）：
```bash
set -a
. /etc/xxgkami.env   # 至少包含 JWT_SECRET、DB_DSN、PORT 等
set +a
nohup ./xxgkami-server > output.log 2>&1 &
```

## 5. 验证
访问 `http://kami.xxg-yyds.com/api/settings/all` 应该返回 JSON。
如果 Nginx 配置正确，不应出现 404；`/api` 前缀缺失时会得到 404。
