package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"wmpfworkbench/internal/cdp"
)

// BreakpointTool wraps the CDP Debugger domain into a small, discoverable
// tool: set position breakpoints, wait for hits, step, inspect scopes and
// resume. All commands are plain CDP (verified against the WMPF bridge); the
// value here is state management and safe defaults, not new protocol features.
type BreakpointTool struct {
	mu          sync.Mutex
	breakpoints map[string]map[string]any // breakpointId -> info
	cursor      string                    // last event cursor used by hit/step
	paused      bool                      // best-effort mirror of runtime pause state
	lastFrames  []any                     // structured call frames from the last pause
}

func newBreakpointTool() *BreakpointTool {
	return &BreakpointTool{breakpoints: map[string]map[string]any{}}
}

var sourceURLSafe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (t *BreakpointTool) Call(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	action := strings.TrimSpace(str(args, "action"))
	if action == "" {
		action = "list"
	}
	switch action {
	case "set_by_name":
		return t.setName(ctx, svc, args)
	case "set_by_script":
		return t.setScript(ctx, svc, args)
	case "hit":
		return t.hit(ctx, svc, args)
	case "step":
		return t.step(ctx, svc, args)
	case "inspect":
		return t.inspect(ctx, svc, args)
	case "resume":
		return t.resume(ctx, svc)
	case "list":
		return t.list(), nil
	default:
		return map[string]any{"ok": false, "error": "未知 action: " + action}, nil
	}
}

// sendDebugger sends a CDP command through the active session and returns
// the parsed "result" object. Callers keep errors as structured data instead
// of leaking raw CDP strings.
func sendDebugger(ctx context.Context, svc *Service, method string, params map[string]any) (map[string]any, error) {
	conn := svc.current()
	if conn == nil {
		return nil, errors.New("CDP 未连接，先调用 cdp_connect")
	}
	rawParams := "{}"
	if params != nil {
		if b, err := json.Marshal(params); err == nil {
			rawParams = string(b)
		}
	}
	// Session.Send already unwraps the protocol envelope and returns the
	// command's `result` object, so parse it directly.
	raw, err := conn.Send(ctx, method, json.RawMessage(rawParams), "")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	result := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("%s 响应解析失败: %w", method, err)
		}
	}
	return result, nil
}

func (t *BreakpointTool) setName(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	name := strings.TrimSpace(str(args, "name"))
	if name == "" || !sourceURLSafe.MatchString(name) {
		return map[string]any{"ok": false, "error": "name 必填，仅允许字母数字 _ . -"}, nil
	}
	line, column := 0, 0
	if v, ok := args["line"]; ok {
		line = intValue(v)
	}
	if v, ok := args["column"]; ok {
		column = intValue(v)
	}
	if line < 0 || column < 0 {
		return map[string]any{"ok": false, "error": "line/column 必须 ≥ 0"}, nil
	}
	if _, err := sendDebugger(ctx, svc, "Debugger.enable", nil); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	// Install the breakpoint BEFORE running the source, otherwise the script
	// has already finished and the breakpoint can never be hit.
	// QuoteMeta turns "." into "\." so the regex matches the literal file name.
	// Using "\\.js" (two backslashes) would match a backslash then any char and
	// never resolve against "name.js".
	pattern := regexp.QuoteMeta(name) + `\.js`
	result, err := sendDebugger(ctx, svc, "Debugger.setBreakpointByUrl", map[string]any{
		"urlRegex": pattern, "lineNumber": line, "columnNumber": column,
	})
	if err != nil {
		return map[string]any{"ok": false, "error": friendlyBreakpointError(err, column)}, nil
	}
	// Execute the source with a sourceURL so the pending breakpoint resolves
	// and the run pauses. A paused runtime makes Runtime.evaluate block until
	// resume, so do it asynchronously.
	if source := strings.TrimSpace(str(args, "source")); source != "" {
		conn := svc.current()
		if conn == nil {
			return map[string]any{"ok": false, "error": "CDP 未连接"}, nil
		}
		expr := source + "\n//# sourceURL=" + name + ".js"
		go func() {
			defer func() { _ = recover() }()
			params, _ := json.Marshal(map[string]any{"expression": expr, "returnByValue": true,
				"awaitPromise": false})
			_, _ = conn.Send(context.Background(), "Runtime.evaluate", json.RawMessage(params), "")
		}()
	}
	id, _ := result["breakpointId"].(string)
	// Remember the cursor before the trigger so hit() will not miss the pause
	// that the source execution is about to produce.
	cursor := ""
	if conn := svc.current(); conn != nil {
		if page, err := conn.Buffer.Read(ctx, cdp.ReadOptions{Limit: 1, Since: "now"}); err == nil {
			cursor = page.NextCursor
		}
	}
	t.mu.Lock()
	t.breakpoints[id] = map[string]any{"id": id, "by": "name", "name": name,
		"line": line, "column": column, "locations": result["locations"]}
	if cursor != "" {
		t.cursor = cursor
	}
	t.mu.Unlock()
	return map[string]any{"ok": true, "breakpoint_id": id, "name": name,
		"line": line, "column": column, "locations": result["locations"],
		"hint": "执行带 //# sourceURL=<name>.js 的脚本即可命中；随后用 action=hit 读取调用栈"}, nil
}

func (t *BreakpointTool) setScript(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	scriptID := strings.TrimSpace(str(args, "script_id"))
	if scriptID == "" {
		return map[string]any{"ok": false, "error": "script_id 必填（从 cdp_scripts 获取）"}, nil
	}
	line, column := 0, 0
	if v, ok := args["line"]; ok {
		line = intValue(v)
	}
	if v, ok := args["column"]; ok {
		column = intValue(v)
	}
	if line < 0 || column < 0 {
		return map[string]any{"ok": false, "error": "line/column 必须 ≥ 0"}, nil
	}
	if _, err := sendDebugger(ctx, svc, "Debugger.enable", nil); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	result, err := sendDebugger(ctx, svc, "Debugger.setBreakpoint", map[string]any{
		"location": map[string]any{"scriptId": scriptID, "lineNumber": line, "columnNumber": column},
	})
	if err != nil {
		return map[string]any{"ok": false, "error": friendlyBreakpointError(err, column)}, nil
	}
	id, _ := result["breakpointId"].(string)
	t.mu.Lock()
	t.breakpoints[id] = map[string]any{"id": id, "by": "script", "script_id": scriptID,
		"line": line, "column": column, "actual_location": result["actualLocation"]}
	t.mu.Unlock()
	return map[string]any{"ok": true, "breakpoint_id": id, "script_id": scriptID,
		"line": line, "column": column, "actual_location": result["actualLocation"]}, nil
}

// hit waits for the next Debugger.paused and returns structured call frames.
func (t *BreakpointTool) hit(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	conn := svc.current()
	if conn == nil {
		return map[string]any{"ok": false, "error": "CDP 未连接"}, nil
	}
	if _, err := sendDebugger(ctx, svc, "Debugger.enable", nil); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	// Prefer the cursor recorded by set_by_name (taken before the trigger), so
	// a pause that already happened is still readable. Otherwise start now.
	t.mu.Lock()
	cursor := t.cursor
	t.mu.Unlock()
	if cursor == "" {
		page, err := conn.Buffer.Read(ctx, readOpts(svc, args, 0))
		if err != nil {
			return map[string]any{"ok": false, "error": "读取游标失败: " + err.Error()}, nil
		}
		cursor = page.NextCursor
	}
	waitMS := 2000
	if v, ok := args["wait_ms"]; ok {
		waitMS = intValue(v)
	}
	if waitMS < 0 || waitMS > 3000 {
		waitMS = 2000
	}
	page, err := conn.Buffer.Read(ctx, readOpts(svc, map[string]any{
		"method_filter": []any{"Debugger.paused"}, "wait_ms": waitMS, "limit": 3,
		"since": cursor,
	}, waitMS))
	if err != nil {
		return map[string]any{"ok": false, "error": "等待断点失败: " + err.Error()}, nil
	}
	events := page.Events
	if len(events) == 0 {
		return map[string]any{"ok": false, "error": "等待超时，未命中断点", "cursor": cursor}, nil
	}
	params, _ := events[len(events)-1]["params"].(map[string]any)
	frames := parseCallFrames(params["callFrames"])
	t.mu.Lock()
	t.cursor = page.NextCursor
	t.paused = true
	t.lastFrames = frames
	t.mu.Unlock()
	return map[string]any{"ok": true, "hit": true, "reason": params["reason"],
		"hit_breakpoints": params["hitBreakpoints"], "call_frames": frames,
		"cursor": page.NextCursor,
		"hint": "用 action=step 步进，action=inspect 读变量，action=resume 恢复"}, nil
}

func (t *BreakpointTool) step(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	direction := strings.TrimSpace(str(args, "direction"))
	if direction == "" {
		direction = "over"
	}
	method := ""
	switch direction {
	case "over":
		method = "Debugger.stepOver"
	case "into":
		method = "Debugger.stepInto"
	case "out":
		method = "Debugger.stepOut"
	default:
		return map[string]any{"ok": false, "error": "direction 只能是 over/into/out"}, nil
	}
	if _, err := sendDebugger(ctx, svc, method, nil); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	conn := svc.current()
	if conn != nil {
		t.mu.Lock()
		cursor := t.cursor
		t.paused = false
		t.mu.Unlock()
		page, err := conn.Buffer.Read(ctx, readOpts(svc, map[string]any{
			"method_filter": []any{"Debugger.paused", "Debugger.resumed"},
			"wait_ms": 1500, "limit": 4, "since": cursor,
		}, 1500))
		if err == nil && len(page.Events) > 0 {
			frames, reason, resumed := []any{}, "", false
			for _, ev := range page.Events {
				if ev["method"] == "Debugger.resumed" {
					resumed = true
					continue
				}
				if ev["method"] == "Debugger.paused" {
					if p, ok := ev["params"].(map[string]any); ok {
						frames = parseCallFrames(p["callFrames"])
						reason, _ = p["reason"].(string)
					}
				}
			}
			t.mu.Lock()
			t.cursor = page.NextCursor
			if len(frames) > 0 {
				t.paused = true
				t.lastFrames = frames
			}
			t.mu.Unlock()
			return map[string]any{"ok": true, "direction": direction, "resumed": resumed,
				"paused": len(frames) > 0, "reason": reason, "call_frames": frames,
				"cursor": page.NextCursor}, nil
		}
	}
	return map[string]any{"ok": true, "direction": direction, "paused": false,
		"hint": "步进命令已发出；用 action=hit 读取新位置"}, nil
}

func (t *BreakpointTool) inspect(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	objectID := strings.TrimSpace(str(args, "object_id"))
	if objectID == "" {
		// Prefer the local scope (real variables) over the script scope, which
		// only exposes __filename.
		t.mu.Lock()
		frames := t.lastFrames
		t.mu.Unlock()
		if len(frames) > 0 {
			if frame, ok := frames[0].(map[string]any); ok {
				if scopes, ok := frame["scopes"].([]any); ok {
					fallback := ""
					for _, item := range scopes {
						scope, ok := item.(map[string]any)
						if !ok {
							continue
						}
						id, _ := scope["object_id"].(string)
						if id == "" {
							continue
						}
						switch scope["type"] {
						case "local":
							objectID = id
						case "script", "global":
						default:
							if fallback == "" {
								fallback = id
							}
						}
						if objectID != "" {
							break
						}
					}
					if objectID == "" {
						objectID = fallback
					}
				}
			}
		}
	}
	if objectID == "" {
		return map[string]any{"ok": false, "error": "object_id 必填（从 hit 的 call_frames.scopes 获取）"}, nil
	}
	props, err := sendDebugger(ctx, svc, "Runtime.getProperties", map[string]any{
		"objectId": objectID, "ownProperties": true,
	})
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	rows := []any{}
	if list, ok := props["result"].([]any); ok {
		for _, item := range list {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := row["name"].(string)
			entry := map[string]any{"name": name}
			if value, ok := row["value"].(map[string]any); ok {
				entry["type"] = value["type"]
				entry["description"] = value["description"]
				entry["value"] = value["value"]
			}
			rows = append(rows, entry)
		}
	}
	return map[string]any{"ok": true, "object_id": objectID, "properties": rows}, nil
}

func (t *BreakpointTool) resume(ctx context.Context, svc *Service) (any, error) {
	_, err := sendDebugger(ctx, svc, "Debugger.resume", nil)
	t.mu.Lock()
	was := t.paused
	t.paused = false
	t.mu.Unlock()
	if err != nil {
		// Not being paused is a success from the caller's point of view: the
		// runtime is running either way.
		if strings.Contains(err.Error(), "while paused") {
			return map[string]any{"ok": true, "resumed": false,
				"note": "运行时未处于暂停状态，无需恢复"}, nil
		}
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "resumed": true, "was_paused": was}, nil
}

func (t *BreakpointTool) list() map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	rows := []any{}
	for _, bp := range t.breakpoints {
		rows = append(rows, bp)
	}
	return map[string]any{"ok": true, "breakpoints": rows, "paused": t.paused,
		"note": "仅列出本工具下的断点；DevTools 面板的断点按 CDP 连接隔离，不会同步"}
}

func parseCallFrames(raw any) []any {
	out := []any{}
	frames, ok := raw.([]any)
	if !ok {
		return out
	}
	for _, item := range frames {
		frame, ok := item.(map[string]any)
		if !ok {
			continue
		}
		row := map[string]any{}
		if id, ok := frame["callFrameId"].(string); ok {
			row["call_frame_id"] = id
		}
		if name, ok := frame["functionName"].(string); ok {
			row["function"] = name
		}
		if loc, ok := frame["location"].(map[string]any); ok {
			row["script_id"] = loc["scriptId"]
			row["line"] = loc["lineNumber"]
			row["column"] = loc["columnNumber"]
		}
		if url, ok := frame["url"].(string); ok && url != "" {
			row["url"] = url
		}
		scopes := []any{}
		if chain, ok := frame["scopeChain"].([]any); ok {
			for _, s := range chain {
				scope, ok := s.(map[string]any)
				if !ok {
					continue
				}
				entry := map[string]any{"type": scope["type"]}
				if name, ok := scope["name"].(string); ok && name != "" {
					entry["name"] = name
				}
				if obj, ok := scope["object"].(map[string]any); ok {
					entry["object_id"] = obj["objectId"]
					entry["description"] = obj["description"]
				}
				scopes = append(scopes, entry)
			}
		}
		row["scopes"] = scopes
		out = append(out, row)
	}
	return out
}

func readOpts(svc *Service, args map[string]any, waitMS int) cdp.ReadOptions {
	methods := []string{}
	if list, ok := args["method_filter"].([]any); ok {
		for _, m := range list {
			if s, ok := m.(string); ok {
				methods = append(methods, s)
			}
		}
	}
	limit := 50
	if v, ok := args["limit"]; ok {
		limit = intValue(v)
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	since, _ := args["since"].(string)
	if v, ok := args["wait_ms"]; ok {
		waitMS = intValue(v)
	}
	if waitMS < 0 || waitMS > 3000 {
		waitMS = 0
	}
	return cdp.ReadOptions{Methods: methods, Limit: limit, Since: since, WaitMS: waitMS, MaxBytes: 40000}
}

func friendlyBreakpointError(err error, column int) string {
	text := err.Error()
	if strings.Contains(text, "Could not resolve breakpoint") {
		return fmt.Sprintf("断点位置无法解析：列 %d 可能超出脚本可执行范围，试试更小的值（如 0 或从 cdp_scripts 确认脚本长度）", column)
	}
	return text
}

func intValue(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}
