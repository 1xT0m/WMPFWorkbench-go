# 用户机与开发机启动差异修复规划

- 日期：2026-11-29
- 状态：规划中，尚未按本文实施
- 范围：WMPFWorkbench-go 的启动前检查、Runtime/Host、账号、目标应用、进程清理、发布构建与诊断
- 目标：让“用户能启动 / 不能启动”的差异落到明确阶段和明确原因，不再把所有问题都显示成“无法启动”

## 1. 结论

当前不是单一 bug。用户机失败通常来自四类差异：

1. **环境门槛**：Runtime 不完整、中文路径、安装目录不可写、VC++/WebView2 缺失、旧进程/端口占用。
2. **账号与目标门槛**：界面账号与宿主 profile 不是同一个、token 过期不可自愈、目标未上架/灰度、二跳 bridge 不可用。
3. **代码级确定性缺陷**：`status != 1` 被判 invalid、二跳提前改写 `active_appid`、`-10` 被静默吞掉、preload appid 无法触发就绪。
4. **发布/版本门槛**：旧 sidecar、旧 `versions`、构建复用本机旧产物、发布目录残留运行数据。

开发机同时满足完整 Runtime、ASCII 路径、可写目录、VC++、WebView2、干净进程、可用账号和可用 bridge，所以这些差异很难在开发机复现。

## 2. 现状证据与问题清单

### 2.1 P0：优先修复

| ID | 问题 | 证据 | 用户症状 |
|---|---|---|---|
| ENV-01 | Runtime 预检只校验 5 个文件，运行需要完整目录 | `native/internal/hostruntime/validate.go:17-23`；`README.md:214` | 预检通过后 host Reset、`g_err=1000`、renderer 不出现 |
| ENV-02 | 宿主用 `CP_ACP` 解码 UTF-8 路径 | `native/worker/main.cpp:96`；`hostcpp/main.cpp:691-695`；`:730-745` | 中文路径下 `[load] base=00000000`，宿主直接退出 |
| ENV-03 | 数据和组件默认写在 exe 同目录 | `native/internal/app/paths.go:30-51`；`native/internal/bundle/bundle.go:50-53` | Program Files/只读目录下组件释放失败，随后报“原生 worker 或自产宿主未构建” |
| ENV-04 | 宿主和 sidecar 依赖 VC++ 运行库，发布包不带 | `hostcpp/build.bat:11-12`；`wxapkg-dump.exe` 导入 `VCRUNTIME140` | 干净系统上 host 无法启动或 sidecar 8 秒超时 |
| ENV-05 | WebView2 缺失时静默退出 | `README.md:192`；`native/cmd/workbench-gui/main.go:1150-1152` | 双击没反应或一闪而退，无任何提示 |
| ACC-01 | 登录账号有两个来源 | `native/internal/hostruntime/manager.go:1188`；`native/internal/account/dumpsource.go:127-131` | 界面显示账号 B，宿主 profile 仍用账号 A，详情/启动结果不一致 |
| ACC-02 | token 过期后的 refresh 签名错误且不持久化 | `native/internal/launch/inputs.go:188`；`:440-444` | `-109 / RC_PARAMS_INVALID`、`42001 access_token expired`；先点“检查账号”才能启动 |
| ACC-03 | `-10` 被吞掉，worker 只退出 1 | `native/internal/hostruntime/manager.go:900`；`native/worker/main.cpp:110` | 只显示 `exit status 1`，没有账号/票据文案 |
| APP-01 | `status != 1` 或 `game_type ∉ {2,3}` 被判 invalid | `native/internal/launch/inputs.go:317-363` | 已下架/灰度/内测目标本应二跳，却被“应用宝详情校验失败”拦住 |
| APP-02 | 二跳提前改写 `active_appid`，假成功 | `native/internal/core/service.go:416-435`；`:154-176` | 显示 `jumped=true`，实际还停在跳板，后续扫错目标 |
| PKG-01 | 旧 sidecar 不随 GUI 退出，旧 `versions` 可能被选中 | `native/internal/dumpclient/client.go:217-291`；`:440`；`native/internal/core/service.go:393-404` | 8788 被旧版占用、扫码登录/导出不可用，找不到该结束哪个进程 |
| PKG-02 | 构建复用本机旧产物且不清理输出目录 | `native/build-release.ps1:22-35`；`:78-90` | 同版本两次下载的二进制不同，发布包可能混入本机运行数据 |

### 2.2 P1：会造成明显差异或错误引导

| ID | 问题 | 证据 | 用户症状 |
|---|---|---|---|
| ENV-06 | 端口 9421/62000 只探测不清理，旧 WeChatAppEx 不主动结束 | `native/internal/hostruntime/manager.go:286-296` | `调试端口已占用`；Hyper-V/WSL 保留端口也会触发 |
| ENV-07 | `WMPF_*` 继承/清除不对称 | `native/worker/main.cpp:108`；`hostcpp/main.cpp:963-974` | `WMPF_DATA_DIR`/`WMPF_RUNTIME_DIR` 被传给 BROWSER 子进程，多个会话可能串数据 |
| OPS-01 | 单会话锁绑定 `<data>`，不同安装目录互不互斥 | `native/internal/hostruntime/manager.go:277-285`；`native/internal/app/paths.go:51` | 两个实例各自起 worker，抢 9421，或第二个报“其他服务实例已有活动会话” |
| OPS-02 | `cleanup unconfirmed` 是默认值，关闭成功不代表清理成功 | `native/internal/hostruntime/manager.go:195-198`；`:1289-1313` | 关闭后 `WeChatAppEx` 仍在，下一次启动继续撞端口 |
| APP-03 | bridge_appid 可用性/类型/entry 会改变二跳 | `native/internal/core/service.go:387-390`；`native/internal/launch/inputs.go:384-404` | 跳板下架/类型变化/带 path 时，表现为目标无法启动 |
| APP-04 | preload/other 让 `appStartSeen` 永远不成立 | `tools/observe_startup_chain.js:19-26`；`native/internal/hostruntime/manager.go:619-621` | 120 秒 watchdog，日志只有 `preload-5`/`other` |
| APP-05 | 本地“包缺失”是 profile 枚举结果 | `native/internal/app/paths.go:58-78`；`native/internal/core/service.go:487-489` | 目标从未成功运行过就显示包缺失，被误解为下载失败 |
| PKG-03 | 长路径没有 `longPathAware`/`\\?\` 处理 | 发布 exe 清单与代码检索 | 深层目录下 `MkdirAll`/`Rename` 报“文件名或扩展名太长” |
| DIA-01 | 诊断只记录 sidecar 账号，不记录宿主 profile 实际账号 | `native/cmd/workbench-gui/diagnostics_environment.go` 的 sidecar 段 | 无法从 ZIP 判断“界面账号”和“实际登录账号”是否分叉 |

### 2.3 P2：时序、网络与兼容性

| ID | 问题 | 证据 | 用户症状 |
|---|---|---|---|
| NET-01 | 登录服务禁用代理，sidecar 使用默认代理 | `native/internal/loginsvc/manager.go:63`；`native/internal/dumpclient/client.go:186` | 公司代理下“登录能用、启动不能”或反之 |
| APP-06 | 地区固定 CN、`international:0` | `native/internal/catalog/online.go:70-77`；`native/internal/launch/inputs.go:330` | 非 CN 账号搜索 0 命中/详情 MISS |
| OPS-03 | `WMPF_CDP` 不在 worker 注入清单，62000 在 Go 侧是字面量 | `hostcpp/main.cpp:788-805`；`native/internal/core/service.go:1073` | 改 `cdp_port` 后调试器仍连 62000，或 `debug_ready` 但脚本无效 |
| OPS-04 | 宿主工作目录三处不一致，`yyb_init_api_config.bin` 无生产者 | `native/worker/main.cpp:108`；`hostcpp/main.cpp:730-731`；`:503-504` | `[play] InitApi len=0`，场景/播放器行为与官方不一致 |
| PERF-01 | 每次 launch 重算约 350MB Runtime 哈希 | `native/internal/hostruntime/validate.go:135-147`；`native/cmd/workbench-gui/main.go:669` | 机械盘/杀软下预检过慢，最终误报 `watchdog` |

## 3. 修复原则

1. **先失败得快、失败得准**：Runtime/安装目录/VC++/WebView2 不满足时，在 host 启动前给出明确错误码。
2. **单一事实源**：账号、bundle 版本、Runtime 路径、端口、会话状态各只有一个来源。
3. **可验证**：每个修复都必须有“用户机失败形态”的回归测试或可重复诊断证据。
4. **不靠用户描述**：诊断 ZIP 必须能回答“哪一层失败、缺什么、版本是什么、账号是谁（脱敏）”。
5. **发布可复现**：同一版本必须对应同一组二进制哈希，不能复用本机历史产物。

## 4. 分阶段修复计划

### 阶段 A：P0 环境与预检

#### A1. Runtime 完整清单进入启动前检查

- 将 `InspectRuntime` 作为启动前唯一预检，不再只依赖 5 个 SHA。
- 预检分两层：
  - `fingerprint`：现有 5 个关键文件，严格 SHA。
  - `completeness`：完整文件清单、必需资源文件、图形栈、`.pak`、`icudtl.dat`、`host/` 目录。
- 预检失败返回结构化错误：
  ```text
  RUNTIME_MISSING
  RUNTIME_MISMATCH
  RUNTIME_INCOMPLETE
  RUNTIME_PATH_NOT_FOUND
  ```
- 错误信息直接列出缺失文件、期望版本、当前路径、获取方式，不再只显示“Runtime 校验失败”。
- 启动失败路径也要把 `InspectRuntime` 的完整缺失列表写入 `failure.json`，不能只在诊断导出时计算。

**验收**

- 只放 5 个关键文件的 Runtime：启动前被拒绝，错误包含所有缺失资源。
- LFS 指针 `flue.dll`：明确报“文件是 Git LFS 指针”。
- 完整 Runtime：预检在可接受时间内通过，host 不启动。

**涉及文件**

```text
native/internal/hostruntime/validate.go
native/internal/hostruntime/manager.go
native/internal/core/service.go
native/cmd/workbench-gui/diagnostics_export.go
native/cmd/workbench-gui/diagnostics_environment.go
```

#### A2. 路径编码统一为 UTF-8/宽字符

- `hostcpp/main.cpp:691-695` 的 `CP_ACP` 改为 `CP_UTF8`，或全程宽字符。
- `GetModuleFileNameA(MAX_PATH)` 改成宽字符 + 动态长度。
- 所有宿主读取的环境变量（`WMPF_RUNTIME_DIR`、`WMPF_ROOT`、`WMPF_DATA_DIR`）统一 UTF-8。
- 增加中文/日文/空格路径启动测试。

**验收**

- 项目放在 `C:\Users\张三\Desktop\小程序工作台` 且 Runtime 在中文路径下，宿主 `LoadLibrary` 成功。
- `events.jsonl` 出现 `installed.host`/`host.InitCore`，不出现 `[load] base=00000000`。

#### A3. 数据目录与安装目录解耦

- root 仍可指向 exe 目录，但 `data/out/config/versions/temp` 默认放：
  ```text
  %LOCALAPPDATA%\WMPFWorkbench
  ```
- 首次写入失败时自动回退并提示，不把 128MB 组件释放失败只写进日志。
- `bundle_error` 上升为 UI 可操作错误，包含：
  - 目标路径
  - 失败文件
  - 可能原因（只读、ACL、杀软隔离、磁盘满）
  - 建议动作

**验收**

- 把 exe 放到 `C:\Program Files\...`，标准用户启动仍能释放组件/写配置。
- 只读目录下首次启动出现明确弹窗，而不是“原生 worker 未构建”。

#### A4. VC++ 与 WebView2 启动检测

- 发布包二选一：
  - 附带 VC++ x64 Redistributable；
  - 或宿主/worker 改为静态 CRT（`/MT`）。
- 启动时检测 WebView2 Runtime，缺失时显示可点击下载提示，不静默 `os.Exit(1)`。
- sidecar 启动失败时区分：
  ```text
  SIDECAR_EXE_MISSING
  SIDECAR_DLL_MISSING
  SIDECAR_PORT_BUSY
  SIDECAR_START_TIMEOUT
  ```

**验收**

- 干净 Win10/11 虚拟机（无 VS、无 WebView2）能给出明确缺失提示。
- 不出现“扫码后 8 秒超时”但实际是缺 DLL。

### 阶段 B：P0 账号与目标应用

#### B1. 账号单一事实源

- 启动前比较：
  - sidecar `account.json` 的当前 openid；
  - 宿主 `runtime-profile` 的 AutoLogin/实际登录 openid；
  - 配置 `selected_account`。
- 三者不一致时不要直接启动，返回：
  ```text
  ACCOUNT_MISMATCH
  ```
  并提供“同步账号 / 重新扫码 / 使用当前 profile”三个明确动作。
- 明确 dump 模式只支持当前 `account.json`，不要把 `accounts/<openid>.json` 当成已生效账号。

**验收**

- 切换账号后启动，实际 host profile 与 sidecar 当前账号一致。
- 人为制造 profile A / sidecar B，启动被阻止并显示两侧账号摘要。

#### B2. token 刷新正确签名与持久化

- 修正 refresh 请求签名，对齐 sidecar 的 salt/key 规则。
- 刷新成功后把新的 `access_token`、`refresh_token`、过期时间写回 sidecar 账号库。
- 刷新失败区分：
  ```text
  TOKEN_EXPIRED
  REFRESH_REJECTED
  REFRESH_SIGNATURE_INVALID
  ```
- 不要要求用户必须先点“检查账号”才能启动。

**验收**

- token 过期后直接启动，自动刷新并成功 mint。
- 刷新两次仍失败时，错误明确指向 refresh，而不是 `-109` 泛化错误。

#### B3. `-10` 不再静默

- `ThirdAppLogin.result.error_code == -10` 也必须产生可读状态：
  ```text
  LOGIN_REQUIRED / TICKET_INVALID
  ```
- worker 退出前写入 `events.jsonl` 的 `ilink.ThirdAppLogin.result` 与失败原因。
- manager 不再只等 `exit status 1`。

**验收**

- 模拟 `-10`：用户看到“票据无效/需要重新登录”，不是 `exit status 1`。
- 日志中能区分 `-10`、`33`、`0xc0000005`。

#### B4. 分类逻辑：invalid 与 unlisted 分开

- `status != 1`、`game_type` 非 2/3、灰度/下架目标统一归为 `unlisted` 或 `not_direct_launchable`，不要归为 `invalid`。
- `invalid` 只用于 appid 格式错误、请求失败、服务端明确拒绝。
- `launchListing` 保留服务端 `code`，不要吞掉。
- 对 `status=0`/内测目标，自动尝试二跳；如果 bridge 不可用，再明确报 `BRIDGE_UNAVAILABLE`。

**验收**

- `status=0` 的目标不再报“应用宝详情校验失败”，而是进入二跳或明确 bridge 不可用。
- `game_type=1` 的目标有单独错误码，不误导为 appid 无效。

#### B5. 二跳真实成功判定

- 在真正完成跳转前，不要改写：
  ```text
  appid
  active_appid
  jumped
  ```
- `active_appid` 只从 runtime 实际上报的目标 appid 读取。
- `directJump` 同时检查：
  - 顶层 `WeixinJSBridge`
  - `appContext` iframe 内的 `wx`/`WeixinJSBridge`
  - `invoke` 的 fail 回调
- `waitTargetActive` 必须在目标 appid 真实出现后才返回成功。

**验收**

- 跳板停留但未跳转时，`jumped=false`，不返回成功。
- 二跳成功后 `active_appid == target`，`scan/decrypt/package` 使用真实目标。

#### B6. bridge 可用性与目标类型

- 启动前验证 bridge：
  - 是否配置；
  - 是否在应用宝可见；
  - `status==1`；
  - `game_type` 是否支持；
  - 是否被当前账号/地区限制。
- 二跳时不要把目标的 `path` 无条件传给跳板；只有 bridge 支持路径跳转时才传。
- 目标为小游戏时，明确提示 bridge 类型不匹配，不要以小程序模式硬拉。

**验收**

- bridge 下架时，错误是 `BRIDGE_UNAVAILABLE`，不伪装成目标失败。
- 小游戏目标的启动模式与 bridge 类型有明确校验。

### 阶段 C：P1 运行时信号、进程与端口

#### C1. preload/other 的 appid 判定

- `preload-*` 不能直接判死，也不能直接判成功。
- 需要额外证据：
  - runtime 内目标 appid；
  - `runtime.Construct` 参数；
  - `devtools.Start` 的 frame/appid；
  - 目标包是否加载。
- 如果只能读到 preload 槽位，记录 `PRELOAD_ONLY`，不要无限等到 120 秒 watchdog。
- `other` 保留原始值并输出诊断，不要静默丢弃。

**验收**

- 目标复用 preload 时能正确判 ready，或明确报 `PRELOAD_ONLY`。
- `preload-7`/`other` 不再表现为无信息的 watchdog。

#### C2. 进程、端口与清理

- 启动前生成 `ProcessInventory`：
  - 工作台宿主；
  - `WeChatAppEx`；
  - worker；
  - sidecar；
  - 端口 9421/62000/8788/18767 的 owner。
- 端口占用错误必须显示 PID、进程名、路径、是否属于当前安装。
- 仅清理当前安装拥有的进程；不要误杀正常微信。
- GUI 退出时调用 `Dump.Stop()`；sidecar 不应永久残留。
- `cleanup_state=unconfirmed` 必须让下一次启动进入“清理确认”流程，而不是直接继续。

**验收**

- 杀掉/强退后再次启动，能看到旧进程并安全清理。
- 8788 被别的程序占用时，错误显示 owner，不是 8 秒超时。

#### C3. 单会话锁与多实例

- 锁文件从 `<data>` 提升到机器级/安装级共享位置，或明确要求所有实例使用同一 data。
- GUI 与 MCP 必须共享同一配置和同一锁。
- `WMPF_HOME`、`WMPF_CONSOLE_CONFIG`、`WXAPKG_REMOTE_HOME` 必须进入诊断环境清单。
- 第二个实例启动时明确提示“已有会话”，并提供“查看/关闭旧会话”。

**验收**

- GUI + MCP 同时启动不会各起一个 worker。
- 不同 data 的两个实例不会抢 9421。

### 阶段 D：P1 发布与版本完整性

#### D1. 构建前清理与确定性产物

- `build-release.ps1` 在打包前清空 `dist/trim`，只允许白名单文件：
  ```text
  wmpf-gui.exe
  LICENSE
  NOTICE
  THIRD_PARTY_NOTICES.md
  manifest.json
  ```
- 禁止把 `data/`、`runtime/`、`out/`、`config/`、`.old-loaded-*` 带入精简包。
- 每次构建重新生成 helper，或校验 helper 文件哈希与源码版本绑定。
- 发布 manifest 增加：
  - 构建时间；
  - Go 版本；
  - helper 哈希；
  - sidecar 哈希；
  - Runtime 期望版本；
  - 是否包含 Runtime。

**验收**

- 连续两次构建同版本，helper 哈希一致或明确不同。
- 发布 ZIP 中不存在 `data/`、`out/`、`runtime/`（除非显式 full 包）。
- 发布包中 `manifest.json` 只列白名单文件。

#### D2. sidecar/versions 解析

- 解析顺序固定：
  1. 当前安装 `data/bin/versions/<current-hash>/wx-dump.exe`；
  2. 显式 `WX_DUMP_EXE` 仅当版本兼容；
  3. 不再按 mtime 猜最新。
- 旧 sidecar 如果在 8788 上：
  - 显示路径/PID/版本；
  - 属于当前安装则安全终止；
  - 不属于则提示用户，不静默复用。
- 增加 sidecar 版本/协议不匹配错误码。

**验收**

- 手动放旧 sidecar 不会覆盖当前版本。
- 旧 sidecar 残留时，登录/导出失败有明确 owner 和动作。

#### D3. 长路径与 ACL

- 发布 exe 增加 `longPathAware` 清单。
- 所有文件操作使用 `\\?\` 前缀或长路径安全封装。
- `versions/<hash>` 释放路径缩短，或使用短哈希目录。
- 对 `Program Files`、OneDrive、共享盘、只读目录做启动测试。

**验收**

- 路径长度 >260 时释放、配置、Runtime 读取均成功。
- ACL 拒绝时错误包含具体路径和 Win32 code。

### 阶段 E：P2 网络、区域与兼容性

#### E1. 代理策略统一

- 登录服务、sidecar、launch mint 统一代理策略。
- 诊断记录：
  - `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` 是否存在（不记录值）；
  - 实际使用的 transport；
  - 失败接口与 HTTP code。
- 对代理环境增加回归测试。

#### E2. 区域与可见性

- `region`/`international` 不再硬编码为 CN/0；从账号或配置读取。
- 非 CN 账号搜索 0 命中时，明确提示“区域不可见”，不要判为 appid 无效。
- 记录 `get_app_detail` 的原始 code 和 listing_state。

#### E3. CDP 端口与工作目录

- `WMPF_CDP` 进入 worker 注入清单，端口由配置传递，不再只依赖 62000 字面量。
- 统一 host/worker/runtime 的当前目录语义。
- `yyb_init_api_config.bin` 要么生成，要么明确移除相关调用，避免 `InitApi len=0`。
- 每次 launch 的 Runtime 哈希增加缓存/quick check，避免重复扫描 350MB。

## 5. 诊断字段补充

当前诊断已包含：

```text
environment.json
runtime-files.json
bundle.json
processes.json
ports.json
```

还需要补充：

1. **宿主 profile 实际账号**：openid 哈希、状态、最后登录时间，不记录原文。
2. **界面账号 vs profile 账号**：`account_mismatch`、两侧哈希。
3. **配置来源**：`WMPF_HOME`、`WMPF_CONSOLE_CONFIG`、`WXAPKG_REMOTE_HOME`、`WMPF_WXAPKG_TOOL`、`WMPF_LOGIN_BIN`。
4. **构建信息**：git commit、build time、helper 哈希、sidecar 哈希。
5. **端口 owner**：PID、进程名、路径、是否属于当前安装。
6. **Runtime 完整性结论**：缺失资源类型、期望版本、实际目录、是否 LFS 指针。
7. **失败分类**：`RUNTIME_*`、`ACCOUNT_*`、`BRIDGE_*`、`PRELOAD_ONLY`、`PORT_BUSY`、`SIDECAR_*`。

## 6. 测试矩阵

### 6.1 环境

| 场景 | 期望 |
|---|---|
| 只有 5 个 Runtime 文件 | 启动前拒绝，列出完整缺失 |
| LFS 指针 `flue.dll` | 明确报 LFS 指针 |
| 中文路径 | host 成功加载 |
| Program Files 只读 | 自动回退 LocalAppData，或明确错误 |
| 无 VC++ | 启动前明确缺失 |
| 无 WebView2 | 弹窗提示，不静默退出 |
| 9421 被占用 | 显示 PID/路径，提示处理 |
| 长路径 >260 | 释放/读取成功 |
| 旧 sidecar 8788 | 显示 owner，不静默复用 |

### 6.2 账号与目标

| 场景 | 期望 |
|---|---|
| profile A / sidecar B | 阻止启动，显示账号不一致 |
| token 过期直接启动 | 自动 refresh 并持久化 |
| refresh 失败 | 明确 `REFRESH_*`，不是 `-109` |
| `-10` | 显示 `LOGIN_REQUIRED/TICKET_INVALID` |
| `status=0` | 进入二跳或 `BRIDGE_UNAVAILABLE`，不是 invalid |
| `game_type=1` | 明确类型不支持 |
| 二跳未真正发生 | `jumped=false`，不返回成功 |
| preload-5 | 正确判定或 `PRELOAD_ONLY` |
| 目标 `other` | 保留原始 appid 并诊断 |

### 6.3 发布

| 场景 | 期望 |
|---|---|
| 构建两次 | helper 哈希可解释 |
| 发布 ZIP | 无 `data/`、`out/`、`runtime/`、旧 exe |
| 旧 versions | 不会被 mtime 选中 |
| 旧配置绝对路径 | 不把导出写到旧安装 |
| 杀软隔离 helper | 报组件释放失败及路径 |

## 7. 实施顺序

### 第一批（阻断用户启动，先做）

1. ENV-01 Runtime 完整预检。
2. ENV-02 `CP_UTF8`。
3. ENV-03 数据目录回退 + `bundle_error` 可见。
4. PKG-02 发布目录清理 + 白名单。
5. ACC-03 `-10` 文案。
6. APP-04 preload/other 不无限等。

### 第二批（账号与目标正确性）

1. ACC-01 账号单一事实源。
2. ACC-02 refresh 签名/持久化。
3. APP-01 invalid/unlisted 分类。
4. APP-02 二跳真实成功判定。
5. APP-03 bridge 预检。

### 第三批（环境与运维）

1. ENV-04 VC++/ENV-05 WebView2。
2. ENV-06/ENV-07 进程、端口、环境变量。
3. OPS-01 单会话锁。
4. PKG-01/03 sidecar、长路径。
5. NET-01 代理、APP-06 区域、OPS-03 CDP 端口。
6. PERF-01 Runtime 哈希缓存。

## 8. 验收标准

整体完成必须满足：

1. 用户提交的失败 ZIP 中，能直接看到：
   - 失败阶段；
   - Runtime 完整性结论；
   - 实际账号 vs 界面账号；
   - helper/sidecar 哈希；
   - 端口/进程 owner；
   - 目标 listing_state 与 bridge 状态。
2. 任何“无法启动”不再只有一个泛化文案，必须有机器可读错误码。
3. 用户不需要先点“检查账号”才能启动。
4. 发布包不包含本机运行数据，同版本产物可复现。
5. 中文路径、Program Files、无 VC++、无 WebView2 至少能给出明确原因。
6. 二跳不会假成功，后续 scan/decrypt 不串目标。

## 9. 风险与回滚

- Runtime 完整预检可能增加启动耗时：先做缓存/quick check，再在启动时异步校验完整清单。
- 数据目录迁移可能影响旧配置：迁移前备份，保留旧路径只读回退。
- 账号单一事实源可能打断旧 profile：提供“使用当前 profile 继续”一次性的兼容选项，但记录警告。
- 分类从 invalid 改为 unlisted 可能增加二跳次数：bridge 预检必须同步上线，避免把错误变成另一种错误。
- 二跳真实判定可能让过去“假成功”的自动化失败：这是预期行为，需要在发布说明中明确。
- 发布白名单可能漏文件：先 dry-run manifest 对比，再启用。

## 10. 非目标

- 不在本次规划中改变 Runtime 的版权/分发方式。
- 不承诺支持所有微信/应用宝版本，只支持明确校验的 5.10.7300.414。
- 不把二跳扩展成任意目标都能启动；bridge 仍受应用宝可见性和账号权限约束。
- 不把诊断日志上传到云端。

## 11. 待确认

1. 是否接受将 `data/` 默认迁到 `%LOCALAPPDATA%`，还是仅做失败回退。
2. 是否随包分发 VC++ Redistributable，或改为静态 CRT。
3. 是否保留旧 profile 的“一次性兼容启动”，还是强制同步账号。
4. 二跳失败时是否自动回退到“仅导出包/仅分析”，还是直接阻断。
5. Runtime 完整清单的启动耗时预算是多少（建议首启 10 秒内，后续 quick check）。
