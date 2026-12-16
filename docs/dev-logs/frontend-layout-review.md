# 前端界面排版 / 布局审查报告

- 项目：`D:\WorkSpace\IdeaProjects\xxgkami`（Vue 3 + Vite + Element Plus）
- 审查方式：静态代码审查（逐文件定位），未改动任何业务源码
- 构建验证：`npm run build` 通过（vite 7.1.6，1604 modules，14.65s；产出 `dist/assets/index-*.js` 1.90 MB、`index-*.css` 464 KB，存在 >500 KB chunk 警告）
- 审查范围：`src/style.css`、`src/App.vue`、`src/components/*`（管理端全部页面与弹窗，用户端主要页面）
- 说明：仓库中部分英文单词在读取时被安全占位符替换（如 `position`、`placeholder` 显示为 `{{PASSWORD_*}}`），本报告按真实语义描述，不引用占位符原文。

## 结论摘要

| 级别 | 数量 |
| --- | --- |
| Critical | 4 |
| High | 11 |
| Medium | 14 |
| Low | 8 |
| 合计 | 37 |

**总体排版评分：6.0 / 10**

桌面端（1366×768 及以上）主体框架可用，此前的"白底白字"问题未再发现；但**弹窗高度失控、表格列宽按比例硬分配、表单控件不撑满、页面内边距各自为政、按钮体系碎片化、移动端基本不可用**六类问题仍然系统性存在，且相互叠加放大。

---

## Critical（功能不可用 / 内容不可达）

### C1 卡密管理编辑弹窗无最大高度与滚动，1366×768 下保存按钮不可达

- 位置：`src/components/KeysManagePage.vue:1560-1566`（`.modal-content`）、`:1598-1600`（`.modal-body`）、`:1638-1643`（`.modal-actions`）、`:1861-1880`（≤480 媒体查询）
- 问题：`.modal-content` 只有 `width:90%; max-width:500px`，没有 `max-height`，`.modal-body` 也没有 `overflow-y:auto`。编辑弹窗依次包含卡密、类型、时长/次数、剩余次数、状态、允许重复验证、同机时长叠加、机器码等字段，实测结构高度约 900px。1366×768 浏览器可视高度约 620-660px，弹窗上下超出视口，底部"取消/保存"完全点不到；≤480px 时虽然 `.modal-content` 改为 `height:100%`，但内部仍不滚动，内容被直接裁掉。
- 触发条件：分辨率 1366×768 及以下打开"编辑卡密"；手机打开任意卡密弹窗。
- 建议：`.modal-overlay { padding: 1rem; overflow-y:auto; align-items:flex-start }`；`.modal-content { max-height: calc(100vh - 2rem); display:flex; flex-direction:column }`；`.modal-body { overflow-y:auto; flex:1; min-height:0 }`；`.modal-actions` 固定在底部不随内容滚动。≤480px 不要再强制 `height:100%`。

### C2 管理端在 ≤768px 整体不可用：侧栏收缩为图标条 + 表格禁止横向滚动

- 位置：`src/components/NavigationBar.vue:247-259`（`.sidebar` 固定 220px）、`:466-480`（≤768 隐藏全部文字与 `.sub-menu`）；`src/components/Dashboard.vue:464-473`（≤768 仍保留 `padding-left:64px`）；`src/components/KeysManagePage.vue:1218-1247`
- 问题：
  1. 移动端侧栏被压成 64px 纯图标条，`.sidebar-nav a span`、`.user-details`、`.sub-arrow`、`.sub-menu` 全部 `display:none`，既无 tooltip 也无抽屉式导航；"设置"二级菜单在移动端完全不可达（只能跳到默认"基本设置"）。
  2. Dashboard 在移动端仍预留 64px 左侧栏，375px 屏内容区只剩 311px，再减去 `dashboard-main` 的 1rem 内边距只剩 279px。
  3. `.keys-table` 是 8 列 `table-layout:fixed` 且 `overflow-x:hidden`，在 279px 宽度下每列按 4%/20%/7%/7%/10%/13%/17%/22% 分配，ID 列约 11px、状态列约 20px、操作列约 61px，文字全部挤成竖排或被裁切，且没有任何横向滚动入口。
- 触发条件：任意管理页在 375-768px 宽度打开。
- 建议：≤768px 改为抽屉式侧栏（汉堡按钮 + overlay，宽度 240px），内容区不再预留 64px；表格容器改为 `overflow-x:auto` 并给 `table` 设 `min-width: 980px`，在移动端保留横向滚动而不是压缩列宽。

### C3 用户管理新建/编辑弹窗无最大高度，768 高度下底部按钮被裁切

- 位置：`src/components/UserManagePage.vue:550-557`（`.modal-content`）、`:598-600`（`.modal-body`）、`:635-641`（`.modal-footer`）
- 问题：`.modal-content { width:500px; max-width:90% }`，无 `max-height`、无 `overflow`。弹窗含用户名、密码、昵称、邮箱、手机号、状态 6 个字段，每个字段约 94px，加 header/footer 总高约 750px。1366×768 可用高度约 640px，弹窗上下溢出，底部"取消/确定"位于视口之外且页面无法滚动（overlay 是 fixed 居中）。
- 触发条件：1366×768 及更低高度打开"新建用户/编辑用户"。
- 建议：同 C1 的 flex + `max-height` 方案；或把 6 个字段改为两列栅格以降低高度。

### C4 接口说明浮动面板固定 440px 宽、可拖出/缩放超出视口，窄屏永久不可见

- 位置：`src/components/ApiManagePage.vue:874-911`（`interfaceDocPanelStyle` 计算属性）、`:931-963`（拖动）、`:965-988`（缩放）、`:3225-3235`（`.interface-doc-panel`）
- 问题：面板默认 `width:440px; height:420px`，`minWidth:300px`，定位 `right:24px; bottom:24px`。在 375-414px 手机上，440px 面板左侧超出视口约 90px，而 `src/style.css:37` 给 `body` 设了 `overflow-x:hidden`，被裁掉的部分无法通过滚动看到。拖动时仅限制 `nx ≤ vw - w`、`ny ≤ vh - 48`，缩放只保证最小值、不保证最大值，用户可以把面板拖到几乎完全出屏或拉到远超视口，且没有"重置位置"按钮。
- 触发条件：≤440px 视口打开"接口文档"浮层；或在任意分辨率拖动/放大面板。
- 建议：默认宽度改为 `min(440px, calc(100vw - 48px))`；拖动与缩放都做上下左右四边 clamp（缩放上限 `vw - 24`、`vh - 24`）；≤768px 直接全屏显示（`inset:0; width:100vw; height:100vh`）；增加"重置位置"。

---

## High（明显错位 / 可用性显著下降）

### H1 卡密表格列宽按百分比硬分配，操作列在任何分辨率都会换行

- 位置：`src/components/KeysManagePage.vue:1240-1247`（列宽）、`:1249-1262`（单元格 padding）、`:1532-1545`（`.action-buttons` / `.btn-sm`）
- 问题：8 列宽度 `4% / 20% / 7% / 7% / 10% / 13% / 17% / 22%`。以 1920 宽为例，Dashboard 主区被 `max-width:1400px` 限制，表格可用宽度约 `1400 - 64(main padding) - 64(table margin) = 1272px`：
  - 操作列 22% ≈ 280px，减去左右 padding 24px 只剩 256px，而 4 个 `.btn-sm`（`min-width:64px`）+ 3 个 4px 间距 = 268px，**即使 1920 也必然换成两行**，行高翻倍且每行按钮数量随卡片状态变化（复制/编辑/启用或暂停/删除），表格出现锯齿状行高。
  - 创建时间列 13% ≈ 165px，减 padding 后 141px；`2025-12-16 10:27:39` 在 0.875rem 下约 130-140px，1366（可用约 118px）和 1440（约 118px）会折成两行。
  - ID 列 4%，1366 下约 43px，减 padding 只剩 19px，3 位以上 ID 即被裁切/换行。
- 触发条件：所有分辨率；列数越多越严重。
- 建议：`table-layout:auto` 或改为 `min-width` 像素列（ID 64、卡密 220、类型 80、状态 84、机器码 140、创建时间 168、剩余 160、操作 180），表格外层 `overflow-x:auto`；操作列按钮改为图标按钮 + tooltip，或收进"更多"下拉，保证单行；操作列表头与按钮统一 `text-align:center`。

### H2 按钮体系碎片化：同一语义按钮在不同页面尺寸、圆角、主色都不同

- 位置与差异：
  - `src/components/ApiManagePage.vue:1985-2003`：`padding:.5rem 1rem; font-size:.85rem; radius:6px; min-height:36px`，主色 `#4f46e5`
  - `src/components/UserManagePage.vue:459-473`：`.85rem / 6px / padding .5 1`，主色 `#4f46e5`
  - `src/components/OrdersManagePage.vue:833-849`：`.875rem / 4px / padding .5 1`，主色 `#2563eb`
  - `src/components/PricingManagePage.vue:250-274`：`.875rem / 4px`，`.btn-sm` 仅 `.25rem .5rem`
  - `src/components/SettingsPage.vue:855-886`：`.85rem / 6px`，主色 `#667eea`
  - `src/components/NotificationPage.vue:495-519`：`1rem / 6px / padding .75 1.5`，主色 `#667eea`
  - `src/components/KeysManagePage.vue:1147-1170`：基础按钮 `padding:.75rem 1.5rem; radius:8px`，`.btn-sm` 为 `.75rem`、圆角 4px；`:1540-1545` 再叠加 `min-width:64px`
- 问题：跨标签切换时，同一个"保存/新建/搜索"按钮在高度（32-48px）、字号（12-16px）、圆角（4/6px）、主色（`#4f46e5` / `#2563eb` / `#667eea`）之间跳变，视觉上不像同一套设计系统；操作列中"编辑/删除"按钮在卡密页、定价页、用户页宽度也不同，导致列宽与行高不一致。
- 触发条件：任意跨页面浏览。
- 建议：抽出全局 `.btn` / `.btn--primary|secondary|danger|sm`（统一高度 36px、字号 .875rem、圆角 6px、主色 `#2563eb`），组件内只保留布局差异；删除各页重复的 `.btn-*` 定义。

### H3 设置页 / 通知页表单控件未设 `width:100%`，输入框只有约 170px

- 位置：`src/components/SettingsPage.vue:751-759`；`src/components/NotificationPage.vue:420-426`
- 问题：两页均只给 `input/select/textarea` 设了 padding、边框、圆角，**没有 `width:100%`**。网格单元最小 300px（`SettingsPage.vue:733-737`、`NotificationPage.vue:396-406`），而浏览器默认 input 宽度约 170-180px，textarea 另有一套默认列宽。结果是每个表单项右侧留下 120px 以上空白，同一行内 input 与 textarea 左右边缘对不齐，与 ApiManagePage/KeysManagePage（均显式 `width:100%`）形成明显反差。
- 触发条件：桌面端任意宽度，1366/1440/1920 均可见。
- 建议：`.setting-item input, .setting-item select, .setting-item textarea { width:100%; box-sizing:border-box }`；textarea 加 `resize:vertical`。

### H4 各管理页内边距各自为政，标题左边缘跨页跳动 24-56px，1920 下再跳 150px

- 位置：
  - `src/components/Dashboard.vue:455-462`：主区 `padding:2rem; max-width:1400px; margin:0 auto`
  - `src/components/KeysManagePage.vue:949-966`：页面 `padding:0`，但 `.section-header` 自带 `padding:2rem` 且白底通栏
  - `src/components/PricingManagePage.vue:209-211`：`padding:1rem`
  - `src/components/OrdersManagePage.vue:722-726`：`padding:1rem`
  - `src/components/AdvancedPage.vue:555`：`padding:24px`
  - `src/components/UserManagePage.vue:324-328`、`ApiManagePage.vue:1832-1837`、`SettingsPage.vue:676-681`、`NotificationPage.vue:325-330`、`OverviewPage.vue:507-512`：`padding:0`
- 问题：内容左边缘 = `220px 侧栏 + 2rem + 页面自身 padding`，在 0/1rem/24px 之间变化，切换标签时标题与表格整体左右跳动 16-40px；卡密页还是"白底通栏 header + 灰底表格"的另一套视觉。1920 宽时 `dashboard-main` 的 `margin:0 auto` 在 1700px 可用宽度内居中，左右各留 150px，内容左边缘比 1440 再向右跳 150px。
- 触发条件：1440 ↔ 1920 切换，或连续切换管理标签。
- 建议：统一页面容器 `padding:0`，由 `.dashboard-main` 统一提供内边距；`max-width` 改为 `1600px` 或取消居中，让内容始终从侧栏右侧固定偏移开始；卡密页 header 改为卡片式，与其他页一致。

### H5 弹窗宽度散落在 400-600px 之间且全部无响应式

- 位置：`UserManagePage.vue:550-557`（500px）、`PricingManagePage.vue:289-295`（500px，overlay 连 padding 都没有）、`KeysManagePage.vue:1560-1566`（500px）、`ApiManagePage.vue:2203-2210`（500px）、`OrdersManagePage.vue:1212-1220`（600px）、`NavigationBar.vue:118-124`（el-dialog 400px）、`AdvancedPage.vue:197/215/236/250/268`（520/540/540/420/480px）、`loginform.vue:1281-1287`（400px）
- 问题：宽度来源三种（固定 `width`、`width:90% + max-width`、Element Plus `width="xxxpx"`），遮罩内边距有的 0、有的 1rem，导致同一产品内弹窗宽度、圆角、留白不一致；Element Plus 的 `width="520px"` 在 375px 屏会直接横向溢出（`el-dialog` 不会自动收缩）。
- 触发条件：≤540px 视口打开任意弹窗；桌面端跨页对比。
- 建议：统一 `--dialog-width: min(560px, calc(100vw - 2rem))`；Element Plus 弹窗改用 `width="min(560px, 92vw)"` 或全局覆写 `.el-dialog { width: min(560px, 92vw) !important }`；遮罩统一 `padding:1rem`。

### H6 API 管理页移动端 6 个操作按钮横排溢出

- 位置：`src/components/ApiManagePage.vue:2165-2170`（桌面纵向 + `min-width:120px`）、`:2332-2335`（≤768 改横向）
- 问题：每张 API Key 卡片有"卡密管理、接口设置、用户管理、编辑、禁用、删除"6 个按钮（`:1-700` 模板）。≤768px 时 `.api-key-actions` 改为 `flex-direction:row` 且 `min-width:auto`，6 个按钮不换行，总宽约 6×90px=540px，远超 375px 屏的卡片内宽（约 280px），横向溢出被 `body overflow-x:hidden` 裁掉。
- 触发条件：375-768px 打开 API 管理。
- 建议：加 `flex-wrap:wrap`，或 2×3 网格，或主操作 + "更多"菜单。

### H7 订单详情弹窗双层滚动，内容与底部按钮滚动行为错位

- 位置：`src/components/OrdersManagePage.vue:1212-1220`（`.modal-content max-height:80vh; overflow-y:auto`）、`:1251-1255`（`.modal-body max-height:400px; overflow-y:auto`）
- 问题：外层 80vh、内层 400px 同时可滚，1366×768 下出现两个嵌套滚动条；滚轮停在内部时只滚内容不滚 header/footer，滚到内层边界后突然滚动外层，底部操作区位置漂移；`modal-actions` 在 `:1409-1414` 位于滚动容器内，长内容时会被滚出视野。
- 触发条件：订单详情包含多条卡密（`.card-keys max-height:200px` 再叠一层）。
- 建议：只保留一层滚动：`.modal-content` flex 列 + `max-height:80vh`，`.modal-body { flex:1; min-height:0; overflow-y:auto; max-height:none }`，footer 固定在底部；`.card-keys` 取消独立滚动或限制为 160px。

### H8 用户端卡密查询：固定 300px 输入框 + 双列描述 + 全功能分页在窄屏溢出

- 位置：`src/components/UserPage.vue:180-192`（`el-input style="width:300px"`）、`:196-205`（`el-descriptions :column="2"`）、`:233-240`（`layout="total, sizes, prev, pager, next, jumper"`）、`:1678-1681`（右对齐）
- 问题：表单 label 宽 100px，输入框固定 300px，再加 10px 间距和"查询"按钮，在 375px 屏的卡片内（宽约 300px）必然横向溢出；`el-descriptions` 固定两列，长卡密/机器码在窄屏被压成多行；分页同时显示 total/sizes/pager/jumper，375px 下总宽超过 500px，`.pagination-wrapper` 还是 `text-align:right`，溢出部分向左不可达。
- 触发条件：≤480px 打开"卡密查询/使用记录"。
- 建议：输入框 `width:100%`，按钮换行到下一行；`el-descriptions :column="isMobile ? 1 : 2"`；移动端分页改用 `layout="prev, pager, next"`。

### H9 接口设置参数行 4 列网格无移动端适配，图标按钮溢出

- 位置：`src/components/ApiManagePage.vue:2901-2906`（`.param-row { grid-template-columns:2fr 1.5fr 3fr 1.5fr }`）、`:2927-2945`（`.row-actions` + 28px `.btn-icon`）
- 问题：≤768px 时没有把 `.param-row` 改为单列。375px 屏弹窗内宽约 327px，四列分别约 90/68/135/68px，最后一列要放"上移/下移/删除"3 个 28px 按钮（含间距约 92px），必然溢出到下一列或被裁切；输入框只有 68px 宽，参数名不可读。
- 触发条件：≤768px 打开"接口设置"。
- 建议：`@media(max-width:768px){ .param-row{ grid-template-columns:1fr; gap:.75rem } .row-actions{ justify-content:flex-start } }`，表头行在移动端隐藏。

### H10 高级功能页固定像素弹窗 + 无断点双列表格

- 位置：`src/components/AdvancedPage.vue:197/215/236/250/268`（`el-dialog width="520px|540px|420px|480px"`）、`:171-193`（`el-row` 两个 `:span="12"`）、`:555`（`padding:24px`）
- 问题：四个弹窗全部固定 px 宽度，手机端溢出；开放平台用两个 `span=12` 各占 50%，没有 `:xs/:sm` 断点，窄屏下每半区约 180px，而表格含 120px+100px+80px 固定列，内容被压缩并出现卡片内部横向滚动；`.advanced-page` 24px 与 Dashboard 2rem、tabs 18px 叠加成三层内边距，1366 下内容实际可用宽度仅约 950px。
- 触发条件：≤768px；1366 下表格列偏挤。
- 建议：弹窗宽度改 `min(540px, 92vw)`；`el-col :xs="24" :sm="24" :md="12"`；页面 padding 改 0，由统一容器控制。

### H11 设置页/通知页 `<label>` 嵌套 `<label>`，开关可能点击两次互相抵消

- 位置：`src/components/SettingsPage.vue:56-62、87-93、106-112、137-143、153-156`；`src/components/NotificationPage.vue:33-35、56-58、65-67、74-76`
- 问题：外层 `<label class="switch-label">` 内再放 `<label class="switch">`，HTML 规范不允许 label 嵌套 label。浏览器会把点击事件同时交给内层和外层 label，两次激活同一个 checkbox，开关出现"点了没反应"或状态闪烁；同时外层 label 的 `for` 语义失效，键盘/读屏行为不可预期。这是排版与交互叠加的隐患。
- 触发条件：点击开关轨道或文字区域。
- 建议：外层改为 `<div class="switch-label">`，只保留内层 `<label class="switch">`；或用 `div` + `role="switch"` 的 Element Plus `el-switch`。

---

## Medium（观感与一致性）

### M1 全局样式污染：`h1` 3.2em、紫色链接、4px 焦点轮廓、`*` 重置

- 位置：`src/style.css:40-43`（`h1{font-size:3.2em}`）、`:17-24`（`a{color:#646cff}`）、`:45-63`（全局 button + `outline:4px auto`）、`:26-30`（`*{margin:0;padding:0}`）
- 问题：`VerifyPage.vue:75` 的 `.verify-header h1` 只设了 margin/color，未设 font-size，直接继承 3.2em ≈ 51px，在 560px 卡片里形成巨大标题，与 14px 副标题严重失衡；任何未显式设色的 `<a>` 都会变紫色；键盘 Tab 到自绘按钮时出现 4px 双层焦点环，与 Element Plus 的 2px 蓝色轮廓不一致；`*` 重置清掉了 `p/ul/dl` 的默认间距，使依赖默认排版的内容（如接口文档、验证结果）间距偏紧。
- 触发条件：`/verify` 页面、含裸链接的页面、键盘导航。
- 建议：删除 `h1` 规则或改为 `h1{font-size:2rem}`；`a` 颜色改为继承或设计色；全局 button 样式限定到具体类；焦点样式统一为 `outline:2px solid #2563eb; outline-offset:2px`；`*` 重置保留但补 `p,ul,ol,dl{margin:0}`。

### M2 `body{overflow-x:hidden}` 掩盖了真实溢出

- 位置：`src/style.css:32-38`
- 问题：多处固定宽度（440px 浮层、520px 弹窗、300px 输入）在窄屏溢出后被直接裁掉，而不是产生可滚动区域，问题被"藏"起来，排查时容易误判为正常。
- 建议：改为 `overflow-x:clip` 仅在确实需要时使用；对具体容器做 `overflow-x:auto`，不要在全站层面禁止横向滚动。

### M3 卡密页 `min-height:100vh` 嵌在已有 padding 的主区内

- 位置：`src/components/KeysManagePage.vue:949-956`
- 问题：页面自身 `min-height:100vh`，而它位于 `dashboard-main`（`padding:2rem`）内部，实际高度 = 100vh + 64px，任何数据量下都会多出一条无意义纵向滚动，底部出现 64px 空白；与其他页高度行为不一致。
- 建议：改为 `min-height:calc(100vh - 64px)` 或直接删除，由 `.dashboard` 的 `min-height:100vh` 承担。

### M4 辅助文字与占位信息对比度不足

- 位置：`UserManagePage.vue:442-450`（`#9ca3af`）、`KeysManagePage.vue:1311-1314`（`#a1a1aa`）、`SettingsPage.vue:932-937`（`#909399`）、`NotificationPage.vue:345-348`（`#666` 可）、`ApiManagePage.vue:3014-3018`（表头 `#64748b` on `#f8fafc`）
- 问题：`#9ca3af` 白底对比度约 2.5:1、`#a1a1aa` 约 2.6:1、`#909399` 约 2.9:1，均低于 WCAG AA 的 4.5:1；`.help-text` 12px 更小，长时间阅读吃力。表头 `#64748b` 约 4.6:1 处于合格边缘。
- 建议：辅助文字统一到 `#6b7280`（4.8:1）或更深；表头用 `#475569`。

### M5 表头与内容对齐不一致

- 位置：`KeysManagePage.vue:1249-1262`（th/td 全部 `text-align:left`）与 `:1532-1538`（操作按钮 `justify-content:center`）；`PricingManagePage.vue:232-243`
- 问题："操作"表头左对齐，下面按钮居中，视觉上表头与内容错位；"状态/类型"列徽标与表头也不在同一基线。定价页表头 `#374151` 与内容 `#111827` 尚可，但列宽完全由内容决定（无 `table-layout:fixed`），长描述会把"价格/操作"挤到窄列。
- 建议：操作列 `th,td{text-align:center}`；类型/状态列同理；定价表加 `table-layout:fixed` 并给描述列 `width:40%`、`word-break:break-word`。

### M6 概览页图表固定 400×200，卡片右侧大片留白

- 位置：`src/components/OverviewPage.vue:59、79`（`canvas width="400" height="200"`）、`:663-674`（容器 240px 高、canvas 仅 `max-width/max-height:100%`）
- 问题：canvas 没有 CSS 宽高，按内在 400×200 渲染；桌面端卡片宽约 600px，图表只占左侧 400px 并居中，右侧/两侧留白明显，且高 DPI 屏上因缓冲区固定而发虚。切换 90 天数据时点密度也不随宽度变化。
- 建议：canvas 设 `width:100%; height:100%`，在 `onMounted/resize` 时按 `clientWidth * devicePixelRatio` 重设缓冲区；或改用 ECharts 自适应容器。

### M7 通知页视觉层级与全站不一致

- 位置：`src/components/NotificationPage.vue:332-348`（header 居中）、`:355-361`（section padding 2rem）、`:376-381`（标题 1.5rem）、`:495-505`（按钮 1rem / .75 1.5）
- 问题：通知页标题居中，其他管理页全部左对齐；section 标题 1.5rem 大于设置页的 1.1rem；按钮比全站大一号。三个页面（设置/通知/维护）本属同一"系统配置"域，却呈现三套尺度。
- 建议：header 左对齐；section 标题统一 1.1rem；按钮并入 H2 的统一按钮类。

### M8 订单筛选栏在中宽度换行后按钮孤立

- 位置：`src/components/OrdersManagePage.vue:774-780`（`flex-wrap:wrap`）、`:827-831`（`.filter-actions{margin-left:auto}`）
- 问题：1024-1200px 时"购买时间 + 两个按钮"一行放不下，`margin-left:auto` 会把按钮推到下一行的最右侧，与上方筛选项左对齐形成断裂；≤768 时按钮 `flex:1` 拉满，但两个按钮文字长短不同（搜索/重置），高度一致、宽度各半，视觉重心偏。
- 建议：给筛选项容器 `flex:1 1 100%` 或改用 CSS Grid（`repeat(auto-fill,minmax(220px,1fr))`），按钮组固定在右下并保持 8px 间距。

### M9 维护页/用户设置页完全没有响应式规则

- 位置：`src/components/MaintenanceAdmin.vue:157-172`（卡片 `padding:2rem; max-width:800px`，`.status-section` flex 两端对齐）、`:186-191`（60×34 开关）；`src/components/UserSettingsPage.vue:132-150`
- 问题：两页都没有任何 `@media`。375px 屏时维护卡片内容宽 = 375 - 64(侧栏) - 32(main) - 64(card padding) ≈ 215px，`status-section` 左侧文案与右侧 60px 开关挤在一行，说明文字被压成 3-4 行；用户设置页 `.setting-item` 的说明与开关同样相互挤压。
- 建议：≤768px 卡片 padding 1rem，`.status-section` 改纵向；`.setting-item` 改 `flex-wrap:wrap` 并让说明占满整行。

### M10 用户端高度锁定 100vh，移动端底部被浏览器栏裁切

- 位置：`src/components/UserPage.vue:1458-1462`（`.user-page{height:100vh}`）、`:1528-1531`（`.main-container{height:calc(100vh - 60px)}`）、`:1561-1565`（主区 padding + `overflow-y:auto`）、`:1567-1569`（`max-width:1200px` 无 `margin:auto`）
- 问题：外层锁 100vh 且内部再算一次 `calc(100vh - 60px)`，移动浏览器地址栏收起/展开时可视高度变化，底部内容被裁；`el-main` 自己已有滚动，外层固定高度造成双重约束。`.content-section` 在 1920 屏左贴侧栏，右侧留出 700px 空白，与后台内容居中的策略相反。
- 建议：外层改 `min-height:100dvh`，`main-container` 用 `flex:1; min-height:0`；内容区加 `margin:0 auto`。

### M11 空状态 / 加载态不统一

- 位置：`PricingManagePage.vue:14-73`（无空状态，只有表头）、`UserManagePage.vue:89-95`（有空状态但无 loading）、`KeysManagePage.vue:56-60`（加载期间先显示"暂无卡密数据"）、`ApiManagePage.vue:2172-2187`（空状态完整）、`OrdersManagePage.vue:140-153`（loading + empty 都有）
- 问题：同为列表页，有的加载时闪"暂无数据"，有的空白一片，有的没有任何 loading；定价页在无数据时只剩一行表头和一个大空白卡片。
- 建议：统一三态组件（loading 骨架 / empty 插图 + 文案 / error 重试），所有列表页接入。

### M12 高级功能页三层内边距挤压内容

- 位置：`src/components/AdvancedPage.vue:555`（24px）→ `.advanced-tabs` 18px（`:558`）→ 表格自身 padding
- 问题：Dashboard 2rem + 24px + 18px = 单侧 98px，1366 下内容宽约 950px；`el-table` 固定列（180+100+220+100+140）已占 740px，描述列只剩约 200px，长插件描述被截断。1920 下虽然宽松，但切页时与其他管理页的左边缘不一致（见 H4）。
- 建议：页面 padding 0；tabs 卡片 padding 12px；表格固定列总宽控制在 600px 内。

### M13 登录/注册/找回密码弹窗在矮屏溢出

- 位置：`src/components/loginform.vue:1267-1287`（`.modal-overlay` 有 1rem padding，`.modal-content` 无 max-height）、`:273、318`（内联 `max-width:400px`）
- 问题：注册表单含登录名、密码、确认密码、邮箱、验证码等多个字段，总高超过 600px；在 1366×768 或更矮的窗口里，`modal-content` 溢出 overlay，底部提交按钮不可达（overlay 为 fixed 居中且不可滚）。
- 建议：`max-height:calc(100vh - 2rem); overflow-y:auto`；或让 `.modal-overlay{overflow-y:auto; align-items:flex-start}`。

### M14 首页浮动卡片在 769-1024px 可能重叠

- 位置：`src/components/HomePage.vue:821-909`（`.visual-container height:400px`；`.card width:260px`，`.card-1/2/3` 绝对定位）、`:1430-1455`（≤768 时 visual 300px、card 200px）
- 问题：1024px 以下 hero 变单列，visual 占满宽度但高度仍 400px，三张 260px 卡片分别定位在 top 5%/60%/bottom 5%，`card-2`（top 60%, right 2%）与 `card-3`（bottom 5%, left 2%）在中部可能与中心 180px logo 视觉重叠；≤768 时高度降到 300px、卡片 200px，重叠概率更高。
- 建议：visual 高度改 `clamp(300px, 42vw, 400px)`；≤768 只保留 1-2 张卡片或改为静态网格。

---

## Low（细节与规范）

### L1 定价弹窗遮罩无内边距，窄屏贴边

- 位置：`src/components/PricingManagePage.vue:276-295`
- 问题：`.modal-overlay` 没有 padding，`.modal-content{width:100%; max-width:500px}`，在 375px 屏弹窗左右完全贴边，圆角与阴影被裁；桌面端则因 `width:100%` 先铺满再被 max-width 限制，行为与其它页不一致。
- 建议：overlay 加 `padding:1rem`，content 改 `width:min(500px,100%)`。

### L2 用户信息值统一使用等宽字体

- 位置：`src/components/UserManagePage.vue:447-450`
- 问题：`.meta-item .value` 对昵称、邮箱、手机号、创建时间全部套 `'Courier New'`，中文昵称在等宽字体下字距怪异，与其他页信息展示不一致。
- 建议：仅 ID/机器码/卡密用等宽，普通文本用正文字体。

### L3 全局 `.card` 与组件内 `.card` 同名

- 位置：`src/style.css:65-67`（`.card{padding:2em}`）与 `HomePage.vue:876-885`（`.card` 绝对定位卡片）
- 问题：当前靠 scoped 属性选择器提高特异性压过全局规则，但顺序或构建变化时容易回归；全局 `.card` 本身也过于通用。
- 建议：删除全局 `.card`，或改名为 `.app-card`。

### L4 首页 scoped `*` 选择器性能

- 位置：`src/components/HomePage.vue:487-491`
- 问题：scoped 下编译为 `*[data-v-xxx]`，对首页所有元素做属性匹配，元素数量多时样式计算开销明显；且该重置与全局 `*` 重置重复。
- 建议：删除组件内 `*` 重置，依赖全局 `box-sizing`。

### L5 `prefers-color-scheme: light` 块冗余

- 位置：`src/style.css:76-87`
- 问题：在已声明 `color-scheme:light` 的前提下又重复 `:root`、`a:hover`、`button` 的浅色值，属于无效代码，容易让人误以为支持深色模式。
- 建议：删除该媒体查询，或补齐真正的深色主题变量。

### L6 接口说明面板拖动的纵向边界过松

- 位置：`src/components/ApiManagePage.vue:948-952`
- 问题：`ny` 上限为 `vh - 48`，只保证 48px 标题栏可见，面板主体可几乎全部拖出屏幕；配合无重置按钮，用户很难找回。
- 建议：纵向 clamp 到 `vh - 120`，并在 header 增加"重置位置"按钮。

### L7 卡密表操作列按钮宽度虽统一，文字与图标基线略有差异

- 位置：`src/components/KeysManagePage.vue:1532-1545`、`:96-123`
- 问题：按钮内 `<i class="fas fa-*">` 与文字之间没有 gap，靠空格换行产生间距；不同图标的可视宽度不同（copy/edit/play/pause/trash），导致同列按钮内文字起始位置不完全一致。
- 建议：按钮设 `display:inline-flex; align-items:center; gap:.35rem`，图标固定 `width:1em; text-align:center`。

### L8 固定高度表格在矮屏产生额外滚动

- 位置：`src/components/AdvancedPage.vue:25`（`height="360"`）、`:103`（`height="420"`）
- 问题：表格高度写死，数据少时大片空白，数据多时表内滚动；768 高度下工具栏 + 360px 表格 + tabs 内边距接近整屏，页面与表内出现双滚动。
- 建议：改 `max-height` 并由容器计算（如 `max-height: calc(100vh - 320px)`），或使用 `el-table` 的 `flexible` 布局。

---

## 分分辨率检查结论

| 分辨率 / 场景 | 结论 |
| --- | --- |
| 1920×1080 | 主体正常；卡片页（用户/API/订单）内容过宽（单卡横跨 1300px），信息密度低；Dashboard 主区居中导致标题左边缘比 1440 右移 150px；卡密操作列仍换行；概览图表固定 400px 留白明显 |
| 1440×900 | 布局基本正常；卡密表时间列/操作列换行；表单页右侧空白大（H3）；弹窗高度在 900 下勉强够用 |
| 1366×768 | 卡密编辑弹窗、用户编辑弹窗底部按钮不可达（C1/C3）；订单详情双层滚动；卡密表时间列折行；通知/设置输入框过窄 |
| 1024×768（平板横屏） | 管理端可用但拥挤；订单筛选按钮换行孤立；高级页双列表格压缩；API 卡片按钮开始拥挤 |
| 768×1024（平板竖屏） | 进入移动断点：侧栏仅图标、二级菜单消失；卡密表 8 列压缩；API 操作按钮横排溢出；多处弹窗固定宽度接近临界 |
| 375×667（手机） | 管理端基本不可用（C2）；接口说明浮层 440px 超出并被裁（C4）；用户端卡密查询 300px 输入溢出、分页溢出；登录注册弹窗可能超出高度 |

## 建议修复顺序（按投入产出比）

1. **统一弹窗骨架**（C1、C3、M13、H5、H7）：一个 `.modal` 组件/flex 骨架（header 固定、body 滚动、footer 固定、`max-height:calc(100vh - 2rem)`），一次性解决 5 处不可达与双层滚动。
2. **卡密表列宽与操作列**（H1、M5、L7）：改像素最小宽 + 外层横向滚动 + 操作列居中/收纳，直接消除最显眼的"列宽不合理、按钮换行"。
3. **表单控件宽度**（H3）：两行 CSS 解决设置/通知页大片空白与不对齐，收益最高。
4. **移动端策略**（C2、C4、H6、H8、H9、H10）：侧栏抽屉化、表格允许横向滚动、弹窗 `min(px,92vw)`、按钮组换行。
5. **页面容器统一**（H4、M3、M12）：去掉各页 padding，由 `.dashboard-main` 统一；卡密页 header 卡片化；去掉 `min-height:100vh`。
6. **按钮设计系统**（H2、M7）：抽全局按钮类，统一高度/字号/圆角/主色。
7. **全局样式清理**（M1、M2、L3、L5）：修 `h1`、`a`、焦点轮廓、`overflow-x:hidden`。
8. **语义与对比度**（H11、M4、L2）：拆嵌套 label，加深辅助文字。
9. **图表与首页细节**（M6、M14、L4、L6、L8）：canvas 自适应、浮动卡片重叠、浮动面板边界。

## 已确认正常 / 此前问题已修复的部分

- 全站未再发现"白底白字"：管理端表格、卡片、弹窗均为深色文字（`#111827` / `#374151` / `#475569`）配白/浅灰底，徽标配色对比度合格。
- 卡密表已使用 `table-layout:fixed`，卡密列有 `text-overflow:ellipsis`，机器码列有 `max-width:120px` 截断，长卡密不再撑破布局（但列宽比例仍需调整，见 H1）。
- 操作列按钮已统一 `min-width:64px`、`justify-content:center`、`white-space:nowrap`，"按钮文字不居中"已修复（宽度仍不足，见 H1）。
- 二级菜单点击后不再自动收起（`NavigationBar.vue:65-70` 保持展开），桌面端行为正常。
- 各页均设置了 `box-sizing:border-box`，未发现因 padding 导致的宽度溢出。
- `npm run build` 通过，无编译错误；仅存在 chunk 体积警告（与排版无关）。