# startup-difference fix & Chinese-path UTF-8 host acceptance (2026-11-29)

## Completed

- Hardened `hostcpp` UTF-8 path handling to be independent of the Windows ANSI code page (`GetACP()`):
  - Added `hostcpp/utf8_path.h` with `Utf8ToWide`, `WideToUtf8`, `GetEnvUtf8` (via `GetEnvironmentVariableW`), and `ReadTextUtf8Path` (via `_wfopen_s`).
  - Updated `hostcpp/main.cpp` to read all path environment variables (`WMPF_RUNTIME_DIR`, `WMPF_DATA_DIR`, `WMPF_ROOT`, `WMPF_LOGIN_BUF`, `WMPF_LAUNCH_CFG`, `WMPF_CWD`, `WMPF_IBC_ROOT`, `WMPF_CLOSE_APPID_FILE`) via `GetEnvUtf8` instead of `getenv()`, and switched `RawLog`, `ReadText`, and `ReportUserDirs` from ANSI APIs (`CreateFileA`, `fopen_s`, `FindFirstFileA`) to wide-char APIs (`CreateFileW`, `_wfopen_s`, `FindFirstFileW`).
  - Added `hostcpp/test_utf8_path.cpp` covering Chinese/Japanese/space path round-trips through `SetEnvironmentVariableW`/`GetEnvUtf8` and file reads via `ReadTextUtf8Path`.
- Rebuilt `hostcpp/wmpfhost_integrated.exe` with `hostcpp/build.bat` (exit 0) and rebuilt the 4-file release package with `native/build-release.ps1`.
- Completed end-to-end Chinese-path MCP `launch` + `close_runtime` verification against the freshly built host binary.

## Why the extra `hostcpp` hardening mattered

The development machine has Windows Beta UTF-8 enabled (`GetACP() == 65001`), where `getenv()` and ANSI file APIs already speak UTF-8. On standard Chinese Windows machines (`GetACP() == 936` GBK), `getenv()` returns GBK bytes while `Utf8ToWide()` decodes as `CP_UTF8`, which would still corrupt non-ASCII paths. Reading directly from `GetEnvironmentVariableW` and opening paths with wide APIs eliminates the `CP_ACP` dependency.

## Build & Unit Tests

```text
hostcpp/build.bat
  exit=0
  wmpfhost_integrated.exe: 350,208 bytes
  sha256: C5843C03D69D61F994A27A96CFCD99128899DC51413FF16E24F0BBF6A5B2357C

hostcpp unit tests (MSVC x64 /std:c++17)
  test_utf8_path:        PASS
  test_window_lifecycle: PASS

native/build-release.ps1 -Out dist
  trim: 4 files (LICENSE, NOTICE, THIRD_PARTY_NOTICES.md, wmpf-gui.exe)
  wmpf-gui.exe: 161,035,776 bytes
  sha256: 5F92FEA0A7D0E36BF55D2F0111E81F6EC855AE61A050A7A98C9605FEE53072D2

go test ./internal/app ./internal/hostruntime ./internal/launch ./internal/account ./internal/core
  PASS (all 5 packages)

go test ./cmd/workbench-gui
  Only known Windows concurrent rename flake: TestWriteDiagnosticZipAtomicReplaceAndCleanup (Access is denied)
```

## Chinese-Path End-to-End MCP Verification

Test root: `<WORKSPACE>/_中文路径验证/WMPF工作台/trim`

```text
initialize    = 200
tools/list    = 200 (40 tools)

launch (elapsed 39.35s, isError=false):
  appid           = wxece3a9a4c82f58c9
  active_appid    = wxece3a9a4c82f58c9
  state           = debug_ready
  cdp_ok          = true
  cdp_websocket   = ws://127.0.0.1:62000
  debug_connected = true
  host_connected  = true
  login_confirmed = true
  launch_confirmed = true
  setup_seen      = true
  app_start_seen  = true
  worker_started  = true
  error           = ""
  ready_failure   = ""
  session_id      = cee11d5cda09bb7b

live process check (before close_runtime):
  wmpfhost_integrated.exe -> .../data/bin/versions/f9d28922bd736d25/wmpfhost_integrated.exe
  size   = 350,208 bytes
  sha256 = C5843C03D69D61F994A27A96CFCD99128899DC51413FF16E24F0BBF6A5B2357C (exact match with repo build)
  wmpf-observer.exe       -> .../data/bin/versions/f9d28922bd736d25/wmpf-observer.exe (67,778,048 bytes)

CDP /json/version:
  Browser = "WMPF owned runtime", Protocol-Version = "1.3", webSocketDebuggerUrl = "ws://127.0.0.1:62000"

close_runtime (elapsed 0.50s):
  ok               = true
  state            = closed
  cleanup_verified = true
  cleanup_state    = verified
  cdp_ok           = false
```

Key `events.jsonl` milestones confirmed in session `cee11d5cda09bb7b`:
- `installed.host` + `host.InitCore` succeeded from Chinese runtime directory.
- `[login] buffer file=.../_中文路径验证/WMPF工作台/trim/data/desktop/sessions/cee11d5cda09bb7b/inputs/login.txt` decoded cleanly with no mojibake.
- `[login] force login: current sidecar account buffer is authoritative` + `[login] manual buffer ready len=296` confirmed both `4e2780e` and `_wfopen_s` UTF-8 file reading.
- `login.confirmed`, `runtime.Construct.return` (`preload=0`), `devtools.SetupContext`, and `cleanup.verified` (`checked_pids=6, remaining_pids=[], job_active_processes=0`).
