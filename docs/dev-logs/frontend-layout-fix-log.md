# 前端排版修复记录

- 项目：`D:\WorkSpace\IdeaProjects\xxgkami`
- 依据：`D:\WorkSpace\IdeaProjects\xxgkami\frontend-layout-review.md`（37 项）
- 范围：仅前端 `src/`，未改后端、未改 API 契约、未提交 git、未部署
- 构建：`npm run build` 通过（vite 7.1.6，1604 modules，~10.8s；CSS 468.93 kB / JS 1.90 MB，仅有 chunk 体积警告）
- 浏览器实测：本环境无管理员账号，未做登录后的真实交互回归；验收以静态规则核对 + 构建通过为准，风险点见文末。

## 统计

| 状态 | 数量 |
| --- | --- |
| fixed（已修复） | 34 |
| partial（部分修复/有限范围） | 2 |
| deferred（延后，附原因） | 1 |
| 合计 | 37 |

---

## Critical

| 编号 | 文件:行（原报告定位） | 修改内容 | 状态 | 验证 |
| --- | --- | --- | --- | --- |
| C1 | `src/components/KeysManagePage.vue:1560-1566 / 1598-1600 / 1638-1643` | `.modal-overlay` 加 `padding:1rem; overflow-y:auto`；`.modal-content` 改 flex 列 + `max-height:calc(100vh - 2rem)`；`.modal-body` `flex:1; min-height:0; overflow-y:auto`；`.modal-header/.modal-actions` `flex-shrink:0`；≤768 与 ≤480 不再强制 `height:100%`，改用 `max-height:calc(100vh - 1rem)` | fixed | 静态核对：编辑弹窗内容区独立滚动、底部操作区固定；build 通过 |
| C2 | `NavigationBar.vue:247-259/466-480`、`Dashboard.vue:464-473`、`KeysManagePage.vue:1218-1247` | NavigationBar 增加移动端汉堡按钮 + 遮罩 + `mobileOpen` 状态；≤768 侧栏改为 240px 抽屉（`left:-240px` / `.mobile-open`），保留文字与二级菜单，收起时点击导航/子菜单自动关闭；Dashboard ≤768 `padding-left:0`、主区 `padding:4rem 1rem 1rem`，进度条 `left:0`；卡密表 `overflow-x:auto` + `table{min-width:1220px}` | fixed | 静态核对断点规则；build 通过；未做手机实机点击回归 |
| C3 | `src/components/UserManagePage.vue:550-557 / 598-600 / 635-641` | 同 C1 的 flex + `max-height:calc(100vh - 2rem)` 方案；`.modal-footer` 固定底部 | fixed | 静态核对；build 通过 |
| C4 | `src/components/ApiManagePage.vue:874-911 / 931-988 / 3225-3235` | 面板样式加 `max-width/max-height:calc(100vw/vh - 32px)`；拖动纵向限制改 `vh-80`；缩放同时做上下限 clamp；新增 `resetDocPanel()` 与标题栏"重置位置"按钮；打开面板时按视口计算初始 440×420；≤768 面板 `!important` 全屏、隐藏缩放手柄 | fixed | 静态核对；build 通过 |

## High

| 编号 | 文件:行 | 修改内容 | 状态 | 验证 |
| --- | --- | --- | --- | --- |
| H1 | `KeysManagePage.vue:1240-1247 / 1532-1545` | 列宽改为 `5/18/7/7/11/13/15/24%`；`table{min-width:1220px}` + 容器 `overflow-x:auto`；操作列 `flex-wrap:nowrap`、`.btn-sm{min-width:60px}`、图标 `width:1em`；类型/状态/操作列（3、4、8）表头与单元格居中 | fixed | 计算：1220×24%−24px padding=268px ≥ 4×60+12=252px，操作列不再换行；build 通过 |
| H2 | `ApiManagePage.vue:1985-2003`、`UserManagePage.vue:459-473`、`OrdersManagePage.vue:833-849`、`PricingManagePage.vue:250-274/360-367`、`SettingsPage.vue:855-886`、`NotificationPage.vue:495-519`、`KeysManagePage.vue:1147-1170` | 统一为字号 .875rem（Keys `.btn-sm` 保留 .75/.8125）、圆角 6px、主色 `#2563eb`/hover `#1d4ed8`、`min-height:36px`、`inline-flex + center`；Pricing/Settings/Notification 主色由 `#667eea`、`#4f46e5` 收敛到 `#2563eb` | fixed | 逐文件规则核对；保留主会话 `.btn-info` 纳入基类、Keys `.btn-sm` 居中的改动 |
| H3 | `SettingsPage.vue:751-759`、`NotificationPage.vue:420-426` | 表单控件补 `width:100%; box-sizing:border-box`；`.input-with-copy input` 补 `min-width:0` 防止撑破 | fixed | 静态核对；build 通过 |
| H4 | `KeysManagePage.vue:949-966`、`PricingManagePage.vue:209-211`、`OrdersManagePage.vue:722-726`、`AdvancedPage.vue:555`、`Dashboard.vue:455-462/504-507` | Keys header 改为透明底 + `padding:0 0 1rem`、表格/分页去掉左右 margin/padding；Pricing/Orders/Advanced 页面 padding 归 0；Dashboard 主区改 `max-width:1600px; margin:0`（取消 1920 居中跳变），进度条内容同步 1600 | fixed | 各页内容左边缘现由 `.dashboard-main` 统一提供；build 通过 |
| H5 | `UserManagePage.vue:550`、`PricingManagePage.vue:276-295`、`KeysManagePage.vue:1547-1566`、`ApiManagePage.vue:2189-2210`、`OrdersManagePage.vue:1212-1220`、`NavigationBar.vue:121`、`AdvancedPage.vue:197/215/236/250/268`、`loginform.vue:1267-1287` | 自绘弹窗统一加 `max-height:calc(100vh - 2rem)` 与 overlay padding/滚动；Element Plus 弹窗宽度改 `min(xxxpx, 92vw)`；`style.css` 增加全局 `.el-dialog{max-width:calc(100vw - 2rem)}` | fixed | 静态核对全部弹窗；build 通过 |
| H6 | `ApiManagePage.vue:2165-2170 / 2332-2335` | `.api-key-actions` 加 `flex-wrap:wrap`；≤768 6 个按钮按 `flex:1 1 calc(50% - .25rem)` 两列排布 | fixed | 375px 下每行 2 个按钮，不再超出卡片 |
| H7 | `OrdersManagePage.vue:1212-1255 / 1409-1414` | 去掉 `.modal-body{max-height:400px}` 内层滚动；`.modal-content` 改 flex 列 + `overflow:hidden`；body `overflow-y:auto; flex:1`；actions `flex-shrink:0` | fixed | 单层滚动；build 通过 |
| H8 | `UserPage.vue:180-192 / 233-240 / 1678-1681` | 查询输入框改 `.card-query-input{width:100%;max-width:300px}`；≤768 分页隐藏 sizes/jumper、分页居中；`el-descriptions` 内容与标签 `word-break:break-all` | fixed | 375px 静态推算无溢出；build 通过 |
| H9 | `ApiManagePage.vue:2901-2906 / 2927-2945` | ≤768 `.param-row` 与 `.param-row.header` 改单列、表头隐藏、`.row-actions` 左对齐；请求方式组允许换行 | fixed | 静态核对；build 通过 |
| H10 | `AdvancedPage.vue:197/215/236/250/268、171-193、555` | 弹窗宽度全部 `min(xxxpx, 92vw)`；开放平台 `el-col` 改 `:xs/:sm=24 :md=12`；页面 padding 0、tabs padding 12；插件/轮播/功能表固定列总宽下调（如 180→150、220→170、150→120） | fixed | 静态核对；build 通过 |
| H11 | `SettingsPage.vue:56-62/87-93/106-112/137-143`、`NotificationPage.vue:33-35/56-58/65-67/74-76` | 8 处外层 `<label class="switch-label">` 改为 `<div class="switch-label">`，消除 label 嵌套与双触发；内层 `label.switch` 保留 | fixed | 模板结构核对；build 通过 |

## Medium

| 编号 | 文件:行 | 修改内容 | 状态 | 验证 |
| --- | --- | --- | --- | --- |
| M1 | `src/style.css:17-63` | `h1` 3.2em→2rem/1.2；链接色 `#646cff`→`#2563eb`；焦点轮廓 4px→`2px solid #2563eb`；VerifyPage 标题显式 1.75rem | fixed | 全局规则核对；build 通过 |
| M2 | `src/style.css:32-38` | 保留 `body{overflow-x:hidden}` 作为固定浮层兜底，未删除；溢出改由各页容器 `overflow-x:auto` 承担 | deferred | 直接移除此规则会让未逐一实测的剩余固定宽度元素产生全站横向滚动，风险高于收益 |
| M3 | `KeysManagePage.vue:949-956` | 移除 `min-height:100vh` | fixed | 不再额外产生 64px 空白滚动 |
| M4 | `UserManagePage.vue:442-450`、`KeysManagePage.vue:1311-1314`、`SettingsPage.vue:932-937`、`ApiManagePage.vue:3014-3018` | `#9ca3af`/`#a1a1aa`/`#909399`/`#64748b` 统一加深为 `#6b7280` 或 `#475569` | fixed | 对比度提升到约 4.5:1 以上（小字仍建议实测） |
| M5 | `KeysManagePage.vue:1249-1262`、`PricingManagePage.vue:232-243` | Keys 3/4/8 列居中；Pricing 表 `table-layout:fixed` + 列宽 `8/44/14/16/18%` + 描述列 `word-break:break-word` | fixed | build 通过 |
| M6 | `OverviewPage.vue:59/79/663-674` | canvas 缓冲区 400×200→800×400，CSS 改 `width:100%;height:auto`，容器 `min-height:240px`，图表填满卡片 | partial | 视觉填充已解决；未引入 `devicePixelRatio` 缩放与 resize 重绘，高分屏清晰度仍需后续处理 |
| M7 | `NotificationPage.vue:332-348/376-381/495-519` | 头部左对齐；section 标题 1.5rem→1.1rem；按钮并入统一规格 | fixed | build 通过 |
| M8 | `OrdersManagePage.vue:774-831` | 新增 `@media(max-width:1200px)`：`.filter-actions{margin-left:0;width:100%;justify-content:flex-end}`；`.info-item` 允许 `overflow-wrap:anywhere` | fixed | 静态核对 |
| M9 | `MaintenanceAdmin.vue:157-172`、`UserSettingsPage.vue:132-150` | 新增 ≤768 媒体查询：维护卡片 padding 1rem、`.status-section` 纵向；用户设置页 padding 10px、`.setting-item` 换行、二维码 200px | fixed | build 通过 |
| M10 | `UserPage.vue:1458-1462/1528-1531/1567-1569` | `.user-page` 改 `min-height:100vh`；`.main-container` 去掉 `calc(100vh-60px)` 改 `flex:1;min-height:0`；`.content-section{margin:0 auto}` | fixed | 移动端地址栏变化不再裁底；build 通过 |
| M11 | `PricingManagePage.vue:26-69`、`UserManagePage.vue:24/89-95`、`KeysManagePage.vue:56-60` | Pricing 两张表加空状态行；UserManage 增加"加载中..."态；Keys 无 loading 数据源，保持空表提示 | partial | Pricing/UserManage 已修复；Keys 组件无 loading 状态可接，需后续补数据层 loading 标志 |
| M12 | `AdvancedPage.vue:554-558/76-91` | 页面 padding 0、tabs 12px；插件/内容表固定列收窄，释放描述列宽度 | fixed | build 通过 |
| M13 | `loginform.vue:1267-1287` | 弹窗 `max-height:calc(100vh - 2rem)` + body 滚动；`.login-container` 补 `100dvh` | fixed | 注册/找回/TOTP 弹窗底部按钮可滚动可达 |
| M14 | `HomePage.vue:821-909/1360-1455` | `.visual-container` 高度改 `clamp(280px,38vw,400px)`；≤1024 隐藏 `.card-3`；≤768 `.hero-visual{height:auto}`、`.card-2` 改底部定位 | fixed | 静态核对；build 通过 |

## Low

| 编号 | 文件:行 | 修改内容 | 状态 | 验证 |
| --- | --- | --- | --- | --- |
| L1 | `PricingManagePage.vue:276-295` | overlay 加 `padding:1rem;overflow-y:auto` | fixed | 375px 不再贴边 |
| L2 | `UserManagePage.vue:447-450` | 移除 `.meta-item .value` 的 `Courier New` | fixed | 中文昵称回归正文字体 |
| L3 | `src/style.css:65-67` | 删除全局 `.card{padding:2em}` | fixed | 首页 scoped `.card` 不受影响 |
| L4 | `HomePage.vue:487-491` | 删除组件内 scoped `*` 重置 | fixed | 依赖全局 `box-sizing` |
| L5 | `src/style.css:76-87` | 删除冗余 `prefers-color-scheme: light` 块 | fixed | build 通过 |
| L6 | `ApiManagePage.vue:948-988` | 纵向拖动 clamp 收紧到 `vh-80`；缩放四边 clamp；新增重置按钮 | fixed | 面板可找回 |
| L7 | `KeysManagePage.vue:1532-1545` | 按钮 `inline-flex + gap:.35rem`，图标固定 `1em` 居中 | fixed | 文字起点一致 |
| L8 | `AdvancedPage.vue:25/103` | `height` 改 `max-height`（360/420），数据少时不再留大片空白 | fixed | build 通过 |

---

## 修改文件清单（18 个）

1. `src/style.css`
2. `src/components/NavigationBar.vue`
3. `src/components/Dashboard.vue`
4. `src/components/KeysManagePage.vue`
5. `src/components/UserManagePage.vue`
6. `src/components/SettingsPage.vue`
7. `src/components/NotificationPage.vue`
8. `src/components/PricingManagePage.vue`
9. `src/components/OrdersManagePage.vue`
10. `src/components/ApiManagePage.vue`
11. `src/components/AdvancedPage.vue`
12. `src/components/OverviewPage.vue`
13. `src/components/HomePage.vue`
14. `src/components/loginform.vue`
15. `src/components/UserPage.vue`
16. `src/components/MaintenanceAdmin.vue`
17. `src/components/UserSettingsPage.vue`
18. `src/components/VerifyPage.vue`

未改：`index.html`、`src/App.vue`、后端与 `dist` 源文件（build 仅重新生成产物）。

## 主会话既有修复保留情况

- `AdvancedPage.vue` 数据分析列宽 `min-width`：保留，未回退。
- `NavigationBar.vue` 二级菜单选中后保持展开：保留（移动端关闭抽屉不影响桌面展开状态）。
- `ApiManagePage.vue` `.btn-info` 纳入统一按钮基类：保留，并在移动端两列布局中一并处理。
- `KeysManagePage.vue` 操作列 `.btn-sm` 居中：保留并补 `nowrap`、图标对齐。

## 仍需主会话注意的风险点

1. **未做登录态浏览器回归**：本环境无管理员账号，移动端抽屉、弹窗滚动、表格横向滚动均为静态规则 + 构建验证，建议在 1366×768 / 375×667 各过一遍。
2. **NavigationBar 根节点改为 fragment**（`nav-shell` + `el-dialog` 两个根）：`display:contents` 不产生布局盒，但仍建议实机确认 Dashboard flex 布局与 el-dialog 挂载无异常。
3. **Keys 表在 <1220px 内容区会出现横向滚动**（这是为保住 4 个操作按钮不换行而做的取舍）；若产品不接受，可改为图标按钮 + tooltip。
4. **M6 图表**仅做视觉填满，未处理 DPR/resize 重绘，高分屏可能略糊。
5. **M2** 保留 `body` 横向裁剪兜底；后续若新增固定宽度元素仍可能被"藏"而非滚动。
6. **M11** Keys 页缺少 loading 数据源，加载瞬间仍会先显示"暂无卡密数据"。
7. Element Plus 弹窗宽度使用 CSS `min()` 字符串，需在目标浏览器（Chrome 90+/Edge 90+）确认；项目自身已用 Vue 3 + Vite，风险较低。