package core

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"wmpfworkbench/internal/netdb"
)

// diff compares two captured requests. When ids are not given it uses the two
// most recent requests for the same URL, which is the common debugging case.
func (n *NetworkTool) diff(ctx context.Context, store *netdb.Store, args map[string]any) (any, error) {
	idA := strings.TrimSpace(str(args, "request_id_a"))
	idB := strings.TrimSpace(str(args, "request_id_b"))
	var recA, recB *netdb.Record
	var err error
	if idA != "" && idB != "" {
		if recA, err = store.Get(ctx, idA); err != nil {
			return map[string]any{"ok": false, "error": "request_id_a 未找到: " + err.Error()}, nil
		}
		if recB, err = store.Get(ctx, idB); err != nil {
			return map[string]any{"ok": false, "error": "request_id_b 未找到: " + err.Error()}, nil
		}
	} else {
		url := strings.TrimSpace(str(args, "url"))
		if url == "" {
			return map[string]any{"ok": false, "error": "需要 request_id_a/request_id_b 或 url"}, nil
		}
		rows, _, qerr := store.List(ctx, netdb.Query{URLContains: url, SortBy: "time", Desc: true, Limit: 2})
		if qerr != nil {
			return map[string]any{"ok": false, "error": qerr.Error()}, nil
		}
		if len(rows) < 2 {
			return map[string]any{"ok": false, "error": "该 URL 少于两条记录，无法对比"}, nil
		}
		if recA, err = store.Get(ctx, rows[1].RequestID); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		if recB, err = store.Get(ctx, rows[0].RequestID); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
	}

	out := map[string]any{"ok": true}
	out["a"] = recordSummary(recA)
	out["b"] = recordSummary(recB)
	out["meta_diff"] = map[string]any{
		"status":      []any{recA.Status, recB.Status},
		"duration_ms": []any{recA.DurationMS, recB.DurationMS},
		"bytes":       []any{recA.Bytes, recB.Bytes},
	}
	out["body_diff"] = compareBodies(recA, recB)
	return out, nil
}

// compareBodies returns a field-level JSON diff when both bodies are JSON, and
// length/line metadata otherwise.
func compareBodies(a, b *netdb.Record) map[string]any {
	out := map[string]any{}
	if len(a.Body) == 0 || len(b.Body) == 0 {
		return map[string]any{"kind": "missing", "a_size": len(a.Body), "b_size": len(b.Body)}
	}
	var av, bv any
	if json.Unmarshal(a.Body, &av) == nil && json.Unmarshal(b.Body, &bv) == nil {
		added, removed, changed := []string{}, []string{}, []string{}
		diffJSON(av, bv, "", &added, &removed, &changed)
		out["kind"] = "json"
		out["added"] = added
		out["removed"] = removed
		out["changed"] = changed
		return out
	}
	out["kind"] = "text"
	out["a_size"] = len(a.Body)
	out["b_size"] = len(b.Body)
	out["a_lines"] = strings.Count(string(a.Body), "\n") + 1
	out["b_lines"] = strings.Count(string(b.Body), "\n") + 1
	return out
}

// diffJSON walks two decoded values, recording added, removed and changed paths.
func diffJSON(a, b any, prefix string, added, removed, changed *[]string) {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			*changed = append(*changed, prefix)
			return
		}
		keys := map[string]bool{}
		for k := range av {
			keys[k] = true
		}
		for k := range bv {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			va, inA := av[k]
			vb, inB := bv[k]
			switch {
			case inA && !inB:
				*removed = append(*removed, path)
			case !inA && inB:
				*added = append(*added, path)
			default:
				diffJSON(va, vb, path, added, removed, changed)
			}
		}
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			*changed = append(*changed, prefix)
			return
		}
		for i := range av {
			diffJSON(av[i], bv[i], fmt.Sprintf("%s[%d]", prefix, i), added, removed, changed)
		}
	default:
		if !reflect.DeepEqual(a, b) {
			*changed = append(*changed, prefix)
		}
	}
}
