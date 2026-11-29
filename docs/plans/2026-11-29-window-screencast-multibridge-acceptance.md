# Window Visibility, Screencast Keepalive & Multi-Bridge Acceptance (2026-11-29)

## Summary of Changes

1. **Two-Hop Bridge Cloaking & Target Window Restoration (`ea816c7`)**
   - `native/internal/core/service.go`: separates user preference (`UserHideWindow`) from temporary bridge hiding (`BridgeHidden = true`). Two-hop launches always start hidden so the bridge window never flashes; once the target applet becomes active, `finishTwoHopWindow` closes the bridge applet first, waits 350ms, and restores the target window only when `UserHideWindow == false`.
   - `native/worker/main.cpp`: replaces `ShowWindow(SW_HIDE)` with layered stealth cloaking (`WS_EX_LAYERED | WS_EX_TRANSPARENT | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE`, alpha=0, `ITaskbarList::DeleteTab`, `HWND_BOTTOM`, skipping `hostPID`), keeping `WS_VISIBLE` true so Chromium keeps compositing. Tracks cloaked windows and restores surviving target windows with `SW_SHOWNOACTIVATE` + `ITaskbarList::AddTab` when switched to `show` (`wmpf-window-mode-<sid>.txt` / `wmpf-unhide-<sid>.flag`).
   - `native/cmd/workbench-gui/main.go` & `frontend/dist/index.html`: adds `SetSessionWindowHidden` backend binding and per-row `显示窗口` / `隐藏窗口` toggle button.

2. **Screencast Keepalive & Background/Unfocused Interaction (`b7e3c72`)**
   - `hostcpp/main.cpp`: injects `--disable-backgrounding-occluded-windows`, `--disable-renderer-backgrounding`, `--disable-background-timer-throttling`, and `--disable-features=CalculateNativeWinOcclusion` into `WeChatAppEx` launches in `DetourCPW` (all switches verified present in `flue.dll` 5.10.7300.414).
   - `native/internal/bridge/server.go`: sends `Emulation.setFocusEmulationEnabled {enabled: true}` when screencast starts or resumes, automatically re-subscribes `Page.startScreencast` across target switches (`setupContext`), and logs raw upstream `Page.screencastVisibilityChanged` while forwarding `visible: true` to DevTools clients while the target WebSocket is alive.

3. **Multi-Bridge Concurrent Sessions (`f7d2b34` + `tools.json`)**
   - `tools/activate_reused_runtime.js`: verified from `flue.dll` 5.10.7300.414 `devtools.Start` (`0x2bac420`, specifically `0x2bac4a1..0x2bac514`) that `runtime+0x258` holds an inline libc++ 24-byte SSO `std::string` URL copied before falling back to `"ws://localhost:9421"`. Injects `"ws://localhost:<targetPort>"` when `launchConfig.targetPort != 9421`.
   - `native/worker/main.cpp` & `tools/native_appid_hook.js`: passes `{appid, sessionId, targetPort}` via `launchConfig` and reads session-scoped `wmpf-jump-target-<sid>.txt` before falling back to the legacy global file.
   - `native/internal/hostruntime/manager.go`: removes the single-session block, allocates per-session profile slots (`runtime-profile` for slot 0, `runtime-profile-slot-<N>` for slot N), per-slot locks, and non-overlapping `(target_port, cdp_port)` pairs (`9421/62000`, `9422/62001`, ...).
   - `native/internal/core/service.go` & `native/contract/data/tools.json`: replaces the single `s.session` with a per-websocket `cdpPool`, adds optional `session_id` routing to `cdp_connect`, `cdp_evaluate`, and `cdp_send`, and closes only the targeted session's CDP connection on `close_runtime`.
   - `native/cmd/workbench-gui/main.go` & `frontend/dist/index.html`: exposes `SelectSession`, displays `(:<cdp_port>)` on session rows, supports clicking a row to switch active bridge, and adds a per-row `关闭` button.

## Automated Tests

```text
node --test tools/activate_reused_runtime.test.cjs                          4/4 PASS
go test -count=1 ./contract ./internal/bridge ./internal/core \
                 ./internal/hostruntime ./internal/app ./internal/launch \
                 ./internal/account                                        ALL PASS
native/worker/build.ps1 -> build/wmpf-observer.exe (67,781,120 B)          PASS
hostcpp/build.bat       -> hostcpp/wmpfhost_integrated.exe                 PASS
native/build-release.ps1 -Out dist -> 4 files, wmpf-gui.exe (161,063,936B) PASS
```

## Live End-to-End Verification (`E:/wxxcx/out/verify_three_features_result.json`)

- **Hidden Window Screencast + Input (Session A `db44060d9fcbb85c`, `wxece3a9a4c82f58c9`, `hide_window=true`)**:
  - `state = debug_ready`, `target_port = 9421`, `cdp_port = 62000`, `profile_slot = 0`
  - `events.jsonl`: `window.cloaked` with `layered: true` (kept `WS_VISIBLE`, alpha=0, off taskbar)
  - Direct CDP WebSocket test while hidden:
    - `Page.screencastVisibilityChanged`: upstream itself emitted `visible: true` (no `"The tab is inactive"`)
    - `Page.screencastFrame`: received live JPEG frames (`frames >= 2`, `max_b64_len = 3216`)
    - `Input.dispatchMouseEvent` (`mousePressed` + `mouseReleased`): both acked (`mouse_acks = 2`)
    - `Runtime.evaluate("100+23")`: returned `123`
- **Concurrent Second Bridge (Session B `1b61a21cb46503d4`, `wxde8ac0a21135c07d`)**:
  - Launched while Session A was still running: allocated `target_port = 9422`, `cdp_port = 62001`, `profile_slot = 1` (`runtime-profile-slot-1`)
  - `events.jsonl`: `debug.set_target_url` `{port: 9422, url: "ws://localhost:9422"}` -> `bridge.ready` on `127.0.0.1:9422` / `127.0.0.1:62001` -> `state = debug_ready`
  - Closing Session A (`cleanup_verified = true`) left Session B completely unaffected: `cdp_evaluate` on Session B returned `"B_after_A_closed:13"`, followed by clean `close_runtime` (`cleanup_verified = true`).
- **Observed Upstream Constraint (Same-Account `ilink` Login)**:
  - Wall-clock evidence: Session B completed `ilink.ThirdAppLogin.result` at `19:13:48.0`, and Session A's `WeChatAppEx` closed its applet 0.4s later (`19:13:48.4`, matching `ilink_20261129.xlog` writes at `19:13:47` / `19:13:48`).
  - Therefore, independent multi-host bridges coexist cleanly at the port/profile/CDP layers, but logging two separate `WeChatAppEx` hosts into Tencent `ilink` with the **same WeChat account** causes the second login to kick the earlier host's applet. Running simultaneous active applets requires either distinct accounts per host, or a future shared-host multi-applet launcher (`LaunchApplet` x N inside one logged-in host).
