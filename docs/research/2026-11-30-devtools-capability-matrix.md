# DevTools 能力矩阵（对照 First，2026-11-30）

修复后实测：`9f47945`（解析阶段 tag 6→0，Sources 放行）。方法：MCP launch
`wx141bfb9b73c970a9` → `debug_ready` → 桥 `127.0.0.1:62000` 逐域探测，
原始数据 `out/_filter_e2e_result.json`。

## 1. 实测结果

| 面板 / 能力 | 探测命令 | 结果 | 结论 |
|---|---|---|---|
| Elements | `DOM.getDocument` | `#document → html`，`document.body=BODY`，`title=GameIndex`，`url=.../page-frame.html` | 可用（真实 DOM） |
| Sources | `Debugger.enable` + scriptParsed + `getScriptSource` | 180~181 个脚本（`servicewechat`、`node:internal`、空 url），scriptId=3 返回 5820 B 源码 | 可用 |
| 断点/暂停 | `setBreakpointByUrl` / `Debugger.pause` / `resume` | `breakpointId=1:5:0:...WAPCAdapterGameIndex.js`；`Debugger.paused` 带 callFrames/location/scopeChain/objectId；resume ok | 可用（命中业务代码待验证） |
| Network | `Network.enable` + `fetch` | `Network.responseReceived`（requestId/frameId/headers/Content-Length） | 可用（真实网络事件） |
| Console | `Runtime.consoleAPICalled` | 文本 + `stackTrace`（`WAPCAdapterGameIndex.js`） | 可用 |
| Performance | `Profiler.start/stop` | 返回 CPU profile（nodes/hitCount/children） | 可用 |
| Memory | `HeapProfiler.enable` | ok（快照未测） | 基础可用 |
| Application | `DOMStorage.enable` / `IndexedDB.enable` | ok | 基础可用 |
| Animations / Layers | `Animation.enable` / `LayerTree.enable` | ok | 基础可用 |
| 多 target | `Target.getTargets` | 1 个 `page`（`GameIndex`，`page-frame.html`，attached） | 单 target |

## 2. 与 First 的对照

- **DevTools 面板**：First 连真实微信的 Chromium page target，Elements /
  Network / Sources / Console 完整；本修复后本项目同样连到真实 page-frame
  target（`document`/`window`/网络栈真实存在），面板能力**对齐**。
- **差异一（多 target）**：First 提供「页面目标」面板，可 `Target.getTargets`
  / `attachToTarget` 切换多个 target；本项目当前单 webview，`Target.getTargets`
  只返回 1 个 page（多 webview/worker 场景未验证）。
- **差异二（多版本）**：First 维护 WMPF 版本偏移表并在线更新；本项目固定
  runtime 5.10.7300.414，自产宿主，不需要微信进程与偏移表。
- **非 CDP 能力**：First 的云函数捕获/重放、wx.* 抓包、路由枚举、wxapkg
  解包、敏感扫描，本项目 1.0.5 已有对应（40 个 MCP 工具 vs First 50 个）。

## 3. 待验证

- 断点**命中业务代码**：`setBreakpointByUrl` 的 `locations` 为空（压缩脚本的
  行号 5 无可断行），需用有效行列（lineNumber 0 + 可执行列）并触发真实执行。
- 多 webview / worker target（`Target.getTargets` 是否多条目）。
- `HeapProfiler.takeHeapSnapshot`、Coverage 面板。

## 4. 补充实测（二轮，2026-11-30）

| 项 | 实测结果 |
|---|---|
| Elements 样式 | `CSS.getComputedStyleForNode`（nodeType=1 的 `<html>`）→ **486 个属性**（color-scheme / position / …） |
| Coverage | `Profiler.takePreciseCoverage` → **19 个脚本**覆盖数据 |
| Heap | `HeapProfiler.startSampling/stopSampling` → 9 个样本；`collectGarbage` ok |
| 多 target | **3 个 page**：`GameIndex(preload-6/6)`、`AppIndex(preload-6/6)`、`GameIndex(wx141bfb9b73c970a9/517)`（最后一个 `attached=true`）；`new Worker(...)` 创建成功但**不新增 target** |
| 断点绑定 | `setBreakpointByUrl` → `locations=[{scriptId:5,line 0,col 17}]`（绑定到实际位置，非空） |
| 断点命中 | `Page.reload` 成功，但 15s 内无 `Debugger.paused`；命中需在业务**可执行行**设断点并走真实业务流程 |

结论：面板能力（Elements / Sources / Network / Console / Performance /
Coverage / Memory 采样）全部可用；**多 target 切换是当前与 First 的唯一结构性
差距**。桥只 attach 活动小程序 target（`getTargets` 中 `attached=true` 的那个），
要支持 First 式「页面目标」切换需要：

1. 桥透传 `Target.attachToTarget {targetId, flatten:true}` 并保存返回的 sessionId；
2. 上行消息带 `sessionId` 时路由到对应 target（需确认 flue devtools 通道支持
   flat session）；
3. GUI 增加 target 列表与切换。

worker（`new Worker` 成功）不是独立 CDP target。

## 5. 多 target attach 与断点命中（四轮，2026-11-30）

- **多 target**：会话中最常见 1 个 page，preload 路径下出现 3 个
  （`GameIndex(preload-6/6)`、`AppIndex(preload-6/6)`、当前小程序页）。
  `Target.attachToTarget {targetId, flatten:true}` 返回 `sessionId`
  （如 `B8756424460E1C4992C21388A7A6C81B`）；`cdp_send` 新增
  `cdp_session_id` 参数，带该字段发 `Runtime.evaluate` → 返回非活动 target 的
  `location.href = https://servicewechat.com/preload-6/6/page-frame.html`，
  **flat-session 路由可用**（桥原本就透传 `sessionId`，只缺 MCP 入口）。
- `Target.createTarget` → `Not supported`（运行时不支持主动创建 target）。
- **断点命中（确定性）**：`Runtime.evaluate('(function(){return 42})')` 取
  `objectId` → `Debugger.setBreakpointOnFunctionCall` → `Runtime.callFunctionOn`
  调用 → `Debugger.paused {reason:"other", hitBreakpoints:["7:1"]}`，断点真实命中。
- `cdp_evaluate` 原固定 `returnByValue:true` 会丢 `objectId`，已加 `by_value`
  参数（默认 true 保持兼容；false 时返回完整 CDP 结果，可取对象/函数 objectId）。

