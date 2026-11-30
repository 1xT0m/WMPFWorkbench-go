package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"wmpfworkbench/internal/cdp"
)

func cdpValue(raw json.RawMessage) (map[string]any, error) {
	var envelope struct {
		Result struct {
			Value map[string]any `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	return envelope.Result.Value, nil
}

func cdpEval(ctx context.Context, conn *cdp.Session, expression string) (map[string]any, error) {
	raw, err := conn.Send(ctx, "Runtime.evaluate", map[string]any{
		"expression": expression, "returnByValue": true, "awaitPromise": false,
	}, "")
	if err != nil {
		return nil, err
	}
	return cdpValue(raw)
}

// jumpMiniProgram triggers one navigateToMiniProgram; the native hook
// (tools/native_appid_hook.js) rewrites the destination AppID inside the native
// JSAPI implementation, so no DOM/button/confirmation interaction is needed.
func (s *Service) jumpMiniProgram(ctx context.Context, args jumpArgs) (any, error) {
	if err := armNativeJumpHook(args.TargetAppID); err != nil {
		return map[string]any{"ok": false, "stage": "arm_native_hook", "error": err.Error()}, nil
	}
	conn := s.current()
	if conn == nil {
		return notConnected(), nil
	}
	if _, err := conn.Send(ctx, "Runtime.enable", map[string]any{}, ""); err != nil {
		return map[string]any{"ok": false, "stage": "runtime_enable", "error": err.Error()}, nil
	}
	trigger, err := cdpEval(ctx, conn, buildJumpTriggerScript(args.TargetAppID))
	if err != nil {
		return map[string]any{"ok": false, "stage": "trigger", "error": err.Error()}, nil
	}
	if ok, _ := trigger["ok"].(bool); !ok {
		return map[string]any{"ok": false, "stage": "trigger", "error": trigger["error"], "detail": trigger}, nil
	}

	deadline := time.Now().Add(jumpTimeout(args))
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var evidence map[string]any
	for {
		if now := time.Now(); now.After(deadline) {
			break
		}
		evidence, _ = cdpEval(ctx, conn, buildJumpEvidenceScript())
		for _, sess := range s.Sessions() {
			if sess["active_appid"] == args.TargetAppID || sess["appid"] == args.TargetAppID {
				return map[string]any{
					"ok": true, "stage": "done", "target": args.TargetAppID,
					"active_appid": args.TargetAppID, "jumped": true,
					"native_hook": true, "evidence": evidence,
				}, nil
			}
		}
		if state, _ := evidence["state"].(string); state == "fail" {
			return map[string]any{
				"ok": false, "stage": "jump_api", "target": args.TargetAppID,
				"native_hook": true, "evidence": evidence,
			}, nil
		}
		select {
		case <-ctx.Done():
			return map[string]any{"ok": false, "stage": "timeout", "error": ctx.Err().Error(), "evidence": evidence}, nil
		case <-ticker.C:
		}
	}
	return map[string]any{
		"ok": false, "stage": "timeout", "target": args.TargetAppID,
		"native_hook": true, "evidence": evidence,
		"error": fmt.Sprintf("target %s did not become active within %dms", args.TargetAppID, args.TimeoutMS),
	}, nil
}
