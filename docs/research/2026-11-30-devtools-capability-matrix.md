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
