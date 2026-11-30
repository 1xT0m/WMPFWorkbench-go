# MCP 工具面审计与精简设计（2026-11-30）

数据来源：`native/contract/data/tools.json`（40 个工具，116 个字段）。
审计脚本：`out/_mcp_audit.py`、`out/_mcp_audit2.py`。

## 1. 客观测量

| 指标 | 数值 |
|---|---|
| 工具数 | 40 |
| 字段总数 | 116 |
| **有字段但无 `required` 的工具** | **24 / 40（60%）** |
| **字段 description 为空** | **9 个**（`jump_mini_program` 8 个、`export_mini_program.concurrency`） |
| 描述 < 40 字符的工具 | 19 / 40 |
| 描述最长 / 最短 | 455（`cdp_local_targets`）/ 13（`route.guard`） |
| 带 schema 示例的工具 | 1（`export_mini_program`） |
| 描述里写了失败语义（`ok=false`/不抛异常） | 3 |
| 描述里写了前置条件（“先…”） | 12 |
| 多工具族 | 7 族占 23 个工具（57.5%） |

工具族：`userscript`×6、`cloud_capture`×4、`wxapi`×4、`route`×3、`scan`×3、`export`×2、`package`×2（`index`+`package.resolve`）。

## 2. 失败模式（按 agent 的实际决策链）

agent 的决策链是：**选工具 → 填参数 → 解读结果**。每一环都有可定位的缺陷：

### M1 必填缺失（最高频）

24 个工具没有 `required`，agent 无法从 schema 知道哪些字段必须给：

- `userscript.add`（5 字段 / 0 必填）：`source`（JS 源码）漏传时服务端才报错，agent 多一轮纠错。
- `export_mini_program`（11 字段 / 0 必填）：`appid` 与 `username` 是二选一，schema 不表达，agent 可能两个都不传。
- `wxapi.replay`（3 字段 / 0 必填）：`api` 必填，`name`/`data` 可选，schema 看不出。
- `scan.rules`（6 字段 / 0 必填）：`action=add` 时才需要 `name/pattern/severity`，schema 无法表达条件依赖。

### M2 字段无描述

`jump_mini_program` 是最严重的一个：`target_appid`（必填核心）、`source_handler`、`button_selector`、`source_x`、`source_y`、`confirm_selector`、`timeout_ms`、`auto_confirm` 全部无描述；`mode` 的 `dom/direct` 语义也没写。agent 只能按字段名猜，`source_handler` 和 `button_selector` 到底二选一还是都传，无从判断。

### M3 描述过短，无法判断“何时用”

19 个 < 40 字符：`route.guard`（13 字：“开启或关闭小程序跳转守卫”）——没写否定方向（是拦截还是放行）、`enabled` 默认 false；`scan.rules`（18 字）——没写 add 需要哪些字段；`userscript.enable/disable/remove`（各 16 字）——需要 `id`，但描述不提。

### M4 动作藏在参数里且没有表

`scan.rules`、`index`、`netlog`、`decrypt_wxapkg`、`export_status` 都有 action 枚举，但描述没有逐 action 的“必需参数 → 返回”映射。agent 必须同时读 schema 的 enum 和推断字段适用性。

### M5 前置链没进 schema

`cdp_scripts` 需要先 `Debugger.enable`、`cdp_events` 需要先 `enable`、`extract_api_surface` 需要 `Network`/`Console` 证据、`export.start` 后要 `export.status`。12 个工具用文字写了“先…”，但 `cdp_connect` 没写“必须先 launch 产生 target”，`jump_mini_program` 没写“必须先 launch 源小程序且 cdp_connect”。

### M6 失败语义缺失

只有 3/40 写“失败返回 ok=false + reason，不抛异常”。其余工具失败时 agent 无法区分“参数错、状态错、还是需要等待”。

### M7 无示例

全库只有 `export_mini_program` 有 `example`。对 `wxapi.replay`（`api`+`data`）、`route.navigate`（`path`+`method`）这类需要拼结构的工具，一个 1 行示例能显著降低首次错误率。

### M8 命名不一致

下划线（`search_mini_programs`、`get_app_detail`、`decrypt_wxapkg`）8 个、点号（`cloud_capture.*` 等）23 个、单词（`launch`）9 个。同一套 registry 里两种分隔符，检索/分组都不整齐。

### M9 功能重叠

- `index`（action=stats/browse/rebuild/packages）与 `search_mini_programs(source=local)`、`package.resolve` 返回重叠。
- `package.resolve` 与 `get_app_detail`（都返回本地包元数据）。
- `export_status` 与 `export_mini_program` 是同一任务的两半。
- `wxapi.delete` / `cloud_capture.delete` 是 `list` 的清理动作。

## 3. 逐工具决策矩阵

| 工具 | 决策 | 理由 |
|---|---|---|
| `search_mini_programs` | 保留 | 高频入口，语义独立 |
| `get_app_detail` | 保留 | 包全貌，独立 |
| `launch` / `close_runtime` | 保留 | 生命周期核心 |
| `jump_mini_program` | 保留（补字段描述） | 唯一跳转绕过路径 |
| `login_status` / `runtime_status` | 保留 | 状态查询 |
| `cdp_local_targets` | 保留（压缩到 150 字） | target 发现 |
| `cdp_connect` / `cdp_evaluate` / `cdp_send` / `cdp_events` / `cdp_scripts` | 保留 | 高频、语义独立；`cdp_send` 是万能透传 |
| `extract_api_surface` | 保留 | 静态面，独立 |
| `decrypt_wxapkg` | 保留 | 离线还原，独立 |
| `netlog` | 保留 | 抓包分析，独立 |
| `userscript.*` 6 | 合并为 `userscript` | CRUD 同族，动作单选 |
| `route.*` 3 | 合并为 `route` | 同族，`navigate` 高频但描述已足 |
| `cloud_capture.*` 4 | 合并为 `cloud_capture` | install/list/replay/clear |
| `wxapi.*` 4 | 合并为 `wxapi` | capture/list/replay/clear |
| `scan.*` 3 | 合并为 `scan` | rules/run/report |
| `export_*` 2 | 合并为 `export` | start/status/list/cancel（async 任务统一） |
| `index` + `package.resolve` | 合并为 `package` | resolve/rebuild/list/stats |

合并后 23 个（保留 16 + 7 个族级工具）。

## 4. 合并后 schema 草案（可直接落地）

关键原则：`action` 用 enum；每个 action 在 description 里写“必需字段 → 返回”；每个字段标“仅 action=X 时使用”；补 `required` 与 1 行示例。

```json
{
  "name": "userscript",
  "description": "管理持久 Userscript（目标 setup 后按 AppID 自动注入）。action 必填：\n- add：name + source 必填，match 为 AppID 数组（默认 []），runAt=document_start|document_end；\n- list：返回 [{id,name,enabled,match}]；\n- remove/enable/disable：id 必填；\n- reload：把启用脚本重装到当前目标。\n失败返回 ok=false + reason。",
  "inputSchema": {
    "type": "object",
    "properties": {
      "action": {"type": "string", "enum": ["add", "list", "remove", "enable", "disable", "reload"]},
      "id": {"type": "string", "description": "仅 remove/enable/disable 使用"},
      "name": {"type": "string", "description": "仅 add 使用"},
      "source": {"type": "string", "description": "仅 add 使用：JavaScript 源码文本"},
      "match": {"type": "array", "items": {"type": "string"}, "description": "仅 add 使用：AppID 匹配列表"},
      "runAt": {"type": "string", "enum": ["document_start", "document_end"], "description": "仅 add 使用"}
    },
    "required": ["action"]
  }
}
```

```json
{
  "name": "wxapi",
  "description": "wx API 捕获与重放。action 必填：\n- capture：request/storage/bridge 传布尔值即时切换，不传保持当前；\n- list：category 过滤（空=全部）；\n- replay：api 必填（如 wx.request），data 为参数对象，name 仅用于定位捕获记录；\n- clear：ids 必填，批量删除。\n调用前需已 launch 并 cdp_connect。",
  "inputSchema": {
    "type": "object",
    "properties": {
      "action": {"type": "string", "enum": ["capture", "list", "replay", "clear"]},
      "request": {"type": "boolean", "description": "仅 capture 使用"},
      "storage": {"type": "boolean", "description": "仅 capture 使用"},
      "bridge": {"type": "boolean", "description": "仅 capture 使用"},
      "category": {"type": "string", "enum": ["", "request", "storage", "bridge"], "description": "仅 list 使用"},
      "api": {"type": "string", "description": "仅 replay 使用"},
      "name": {"type": "string", "description": "仅 replay 使用"},
      "data": {"type": "object", "description": "仅 replay 使用"},
      "ids": {"type": "array", "items": {"type": "string"}, "description": "仅 clear 使用"}
    },
    "required": ["action"]
  }
}
```

```json
{
  "name": "export",
  "description": "小程序包导出任务（异步）。action 必填：\n- start：appid 或 username 二选一，version_type 0 正式/1 体验/2 开发/999 预览，version 空取最新；立即返回 task_id；\n- status：task_id 查单个，空查最近一个；\n- list：最近任务；\n- cancel：task_id 取消。\n结果 done 时含 out_dir/unpacked_dir/packages。",
  "inputSchema": {
    "type": "object",
    "properties": {
      "action": {"type": "string", "enum": ["start", "status", "list", "cancel"]},
      "appid": {"type": "string", "description": "仅 start 使用（与 username 二选一）"},
      "username": {"type": "string", "description": "仅 start 使用（与 appid 二选一）"},
      "version_type": {"type": "integer", "enum": [0, 1, 2, 999], "description": "仅 start 使用"},
      "version": {"type": "string", "description": "仅 start 使用；空取最新"},
      "task_id": {"type": "string", "description": "仅 status/cancel 使用"}
    },
    "required": ["action"]
  }
}
```

```json
{
  "name": "scan",
  "description": "敏感信息扫描与规则管理。action 必填：\n- rules：子 action=list/add/update/remove，add 需 name+pattern(+severity)，update/remove 需 name；\n- run：path 省略则用当前目标，返回命中列表；\n- report：返回最近 HTML 报告路径。",
  "inputSchema": {
    "type": "object",
    "properties": {
      "action": {"type": "string", "enum": ["rules", "run", "report"]},
      "rules_action": {"type": "string", "enum": ["list", "add", "update", "remove"], "description": "仅 action=rules 使用"},
      "path": {"type": "string", "description": "仅 action=run 使用"},
      "name": {"type": "string", "description": "仅 action=rules 且 rules_action=add/update/remove 使用"},
      "pattern": {"type": "string", "description": "仅 action=rules 且 rules_action=add/update 使用"},
      "severity": {"type": "string", "description": "仅 action=rules 且 rules_action=add/update 使用"}
    },
    "required": ["action"]
  }
}
```

## 5. A/B 验证方案（在 1.1.0 前跑）

**目标**：证明 23 工具 + 补全的 schema 不劣于 40 工具。

**任务集（20 条，覆盖每族至少 2 条）**：

1. 列出已捕获的 wx.request 调用
2. 重放上一次 wx.request，参数 `{"url":"https://example.com/a"}`
3. 清除已捕获的 wx API 记录
4. 查看当前小程序的云函数调用列表
5. 重放云函数 `login`，参数 `{...}`
6. 新增 userscript：名字 dev，源码 `console.log(1)`，匹配 wx141bfb9b73c970a9
7. 停用 id=abc 的 userscript
8. 列出当前小程序的路由
9. 跳到 `pages/index/index`
10. 打开跳转守卫
11. 列出扫描规则
12. 添加规则：name=auth，pattern=`token\s*=`，severity=high
13. 扫描当前小程序源码
14. 导出 appid `wx141bfb9b73c970a9` 的包
15. 查最近导出任务的进度
16. 启动 `wx141bfb9b73c970a9`
17. 连接调试桥并列出脚本
18. 在页面求值 `location.href`
19. 启用 Network 域并读事件
20. 解密当前会话的小程序包

**指标**（每条跑 N=5 次取均值）：
- 首次工具名正确率；
- 首次参数正确率（必填齐全、枚举合法）；
- 平均纠错轮数；
- 任务完成率（允许模拟执行，只看 tool_calls）。

**判定**：合并组首次工具名正确率 ≥ 基线 -5pp、参数正确率 ≥ 基线、平均轮数不增 → 通过；否则回退该族，只修 schema 不合并。

**实现**：任务集 JSON + 两套 registry（旧 40 / 新 23），让被测模型只输出 tool_calls（不执行），脚本对比 `name` 与 `arguments`。不需要真实会话，避免账号/环境抖动。

## 6. 迁移

- 合并是 breaking change：1.1.0 切换，发布说明列出旧名→新名映射。
- 如需平滑：保留旧名作为一版别名，内部转成 `{action: ...}` 调用，成本低。
- `tool_catalog_version`（config 已有）随 registry 升级，GUI 显示版本。

## 7. 结论

1. **当前影响 agent 最大的问题不是工具数量，而是 schema 质量**：60% 工具无 `required`、9 个关键字段无描述、只有 1 个示例。这些缺陷直接造成“参数漏传/猜错”，比“工具太多”严重。
2. **精简的净收益在族内**：7 族 23 个工具合并为 7 个，选择空间减 43%，同族动作歧义消除；代价是多一步 action 选择，必须用逐 action 描述 + enum + 示例补足。
3. **高频独立能力不合并**：CDP 6 个、launch/close、search/get_app_detail、decrypt、extract 等 16 个保留。合并只针对低频管理动作。
4. **落地顺序**：先补 schema（required/字段描述/示例/失败语义）→ 再 A/B → 通过才合并。补 schema 是零风险、立即收益；合并是有测试门槛的破坏性变更。

## 8. 修复进展

- `2895814`：`cdp_scripts` 描述改为“scriptParsed 已放行”（原写 count 通常为 0）；`cdp_local_targets` 补 attach 用法；`cdp_evaluate` 补 `by_value`。
- `8bb0c26`：修正误导性字段描述（`userscript.add.source`、`route.navigate.method`、`cloud_capture.replay.name`、`wxapi.replay.name`、`runtime_status.include_processes`），去掉免责句与过时案例。
- `fd05c5c`：补齐 7 个工具的 `required` + `export_mini_program` 的 anyOf 二选一。
- 本轮：补齐 9 个空字段描述（`jump_mini_program` 8 个 + `export_mini_program.concurrency`），为 6 个高频工具加 `examples`（launch / search_mini_programs / cdp_evaluate / cdp_send / cdp_scripts / wxapi.replay）。
- 待做：20 任务 A/B、7 族合并（40 → 23）。
