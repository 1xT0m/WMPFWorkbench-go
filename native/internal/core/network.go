package core

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"wmpfworkbench/internal/cdp"
)

// NetworkTool keeps a structured table of network requests built from CDP
// Network.* events and answers list/get/search queries over it. The table is
// per-connection and rebuilt when the bridge changes.
type NetworkTool struct {
	mu       sync.Mutex
	connKey  string
	cursor   string
	started  bool
	enabled  bool
	requests map[string]*netRequest
	order    []string
}

type netRequest struct {
	ID          string
	URL         string
	Method      string
	ResourceType string
	Status      int
	StatusText  string
	MimeType    string
	RequestHeaders  map[string]any
	ResponseHeaders map[string]any
	PostData    string
	StartedAt   time.Time
	ResponseAt  time.Time
	FinishedAt  time.Time
	EncodedBytes float64
	Failed      bool
	ErrorText   string
}

func newNetworkTool() *NetworkTool {
	return &NetworkTool{requests: map[string]*netRequest{}}
}

func (n *NetworkTool) resetFor(conn *cdp.Session) {
	key := ""
	if conn != nil {
		key = fmt.Sprintf("%p", conn)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.connKey != key {
		n.connKey = key
		n.cursor, n.started, n.enabled = "", false, false
		n.requests = map[string]*netRequest{}
		n.order = nil
	}
}

// ensureEnabled turns on the Network domain once per connection so
// requestWillBeSent/responseReceived events start flowing.
func (n *NetworkTool) ensureEnabled(ctx context.Context, svc *Service) error {
	n.mu.Lock()
	enabled := n.enabled
	n.mu.Unlock()
	if enabled {
		return nil
	}
	if _, err := sendDebugger(ctx, svc, "Network.enable", nil); err != nil {
		return err
	}
	n.mu.Lock()
	n.enabled = true
	n.mu.Unlock()
	return nil
}

// collect drains new Network.* events since the last cursor into the table.
func (n *NetworkTool) collect(ctx context.Context, conn *cdp.Session) {
	for {
		n.mu.Lock()
		since := ""
		if n.started {
			since = n.cursor
		}
		n.mu.Unlock()
		page, err := conn.Buffer.Read(ctx, cdp.ReadOptions{
			Methods: []string{"Network.requestWillBeSent", "Network.responseReceived",
				"Network.loadingFinished", "Network.loadingFailed"},
			Limit: 200, Since: since, WaitMS: 0, MaxBytes: 40000,
		})
		if err != nil || len(page.Events) == 0 {
			n.mu.Lock()
			if err == nil {
				n.cursor = page.NextCursor
				n.started = true
			}
			n.mu.Unlock()
			return
		}
		n.mu.Lock()
		for _, ev := range page.Events {
			n.applyLocked(ev)
		}
		n.cursor = page.NextCursor
		n.started = true
		n.mu.Unlock()
		if !page.HasMore {
			return
		}
	}
}

func (n *NetworkTool) applyLocked(ev map[string]any) {
	method, _ := ev["method"].(string)
	params, _ := ev["params"].(map[string]any)
	if params == nil {
		return
	}
	id, _ := params["requestId"].(string)
	if id == "" {
		return
	}
	req, ok := n.requests[id]
	if !ok {
		req = &netRequest{ID: id}
		n.requests[id] = req
		n.order = append(n.order, id)
	}
	switch method {
	case "Network.requestWillBeSent":
		if r, ok := params["request"].(map[string]any); ok {
			req.URL, _ = r["url"].(string)
			req.Method, _ = r["method"].(string)
			if h, ok := r["headers"].(map[string]any); ok {
				req.RequestHeaders = h
			}
			if pd, ok := r["postData"].(string); ok {
				req.PostData = pd
			}
		}
		if t, ok := params["type"].(string); ok {
			req.ResourceType = t
		}
		req.StartedAt = time.Now()
	case "Network.responseReceived":
		if r, ok := params["response"].(map[string]any); ok {
			if s, ok := r["status"].(float64); ok {
				req.Status = int(s)
			}
			if st, ok := r["statusText"].(string); ok {
				req.StatusText = st
			}
			if mt, ok := r["mimeType"].(string); ok {
				req.MimeType = mt
			}
			if h, ok := r["headers"].(map[string]any); ok {
				req.ResponseHeaders = h
			}
		}
		if t, ok := params["type"].(string); ok {
			req.ResourceType = t
		}
		req.ResponseAt = time.Now()
	case "Network.loadingFinished":
		if b, ok := params["encodedDataLength"].(float64); ok {
			req.EncodedBytes = b
		}
		req.FinishedAt = time.Now()
	case "Network.loadingFailed":
		req.Failed = true
		if e, ok := params["errorText"].(string); ok {
			req.ErrorText = e
		}
		req.FinishedAt = time.Now()
	}
}

func (n *NetworkTool) Call(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	conn := svc.current()
	if conn == nil {
		return map[string]any{"ok": false, "code": "not_connected", "error": "先调用 cdp_connect"}, nil
	}
	n.resetFor(conn)
	if err := n.ensureEnabled(ctx, svc); err != nil {
		return map[string]any{"ok": false, "error": "Network.enable 失败: " + err.Error()}, nil
	}
	action := strings.TrimSpace(str(args, "action"))
	if action == "" {
		action = "list"
	}
	switch action {
	case "list":
		return n.list(ctx, conn, args)
	case "get":
		return n.get(ctx, svc, args)
	case "search":
		return n.search(ctx, svc, args)
	case "clear":
		n.mu.Lock()
		n.requests = map[string]*netRequest{}
		n.order = nil
		n.mu.Unlock()
		return map[string]any{"ok": true, "cleared": true}, nil
	default:
		return map[string]any{"ok": false, "error": "未知 action: " + action}, nil
	}
}

func (n *NetworkTool) list(ctx context.Context, conn *cdp.Session, args map[string]any) (any, error) {
	n.collect(ctx, conn)
	n.mu.Lock()
	reqs := make([]*netRequest, 0, len(n.requests))
	for _, r := range n.requests {
		reqs = append(reqs, r)
	}
	n.mu.Unlock()

	filtered := reqs[:0]
	var urlRe *regexp.Regexp
	if pattern := strings.TrimSpace(str(args, "url_regex")); pattern != "" {
		if re, err := regexp.Compile(pattern); err == nil {
			urlRe = re
		}
	}
	contains := strings.ToLower(strings.TrimSpace(str(args, "url_contains")))
	method := strings.ToUpper(strings.TrimSpace(str(args, "method")))
	statusMin := integer(args, "status_min")
	typeFilter := strings.ToUpper(strings.TrimSpace(str(args, "type")))
	for _, r := range reqs {
		if urlRe != nil && !urlRe.MatchString(r.URL) {
			continue
		}
		if contains != "" && !strings.Contains(strings.ToLower(r.URL), contains) {
			continue
		}
		if method != "" && strings.ToUpper(r.Method) != method {
			continue
		}
		if typeFilter != "" && strings.ToUpper(r.ResourceType) != typeFilter {
			continue
		}
		if statusMin > 0 && r.Status < statusMin {
			continue
		}
		if onlyFailed, _ := args["only_failed"].(bool); onlyFailed && !r.Failed {
			continue
		}
		filtered = append(filtered, r)
	}
	sortBy := strings.ToLower(strings.TrimSpace(str(args, "sort_by")))
	desc := strings.EqualFold(strings.TrimSpace(str(args, "order")), "desc")
	sort.SliceStable(filtered, func(i, j int) bool {
		less := false
		switch sortBy {
		case "size":
			less = filtered[i].EncodedBytes < filtered[j].EncodedBytes
		case "status":
			less = filtered[i].Status < filtered[j].Status
		case "duration":
			less = filtered[i].duration() < filtered[j].duration()
		case "url":
			less = filtered[i].URL < filtered[j].URL
		default: // time
			less = filtered[i].StartedAt.Before(filtered[j].StartedAt)
		}
		if desc {
			return !less
		}
		return less
	})
	total := len(filtered)
	offset := integer(args, "offset")
	if offset < 0 {
		offset = 0
	}
	limit := integer(args, "limit")
	if limit < 1 || limit > 500 {
		limit = 100
	}
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	items := []any{}
	for _, r := range filtered[offset:end] {
		items = append(items, r.summary())
	}
	return map[string]any{"ok": true, "total": total, "offset": offset, "limit": limit,
		"items": items, "next_cursor": n.cursor,
		"note": "表由 CDP Network.* 事件累积，按连接隔离；netlog 文件另行落盘"}, nil
}

func (n *NetworkTool) get(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	id := strings.TrimSpace(str(args, "request_id"))
	if id == "" {
		return map[string]any{"ok": false, "error": "request_id 必填（从 list/search 获取）"}, nil
	}
	n.mu.Lock()
	req, ok := n.requests[id]
	var snapshot netRequest
	if ok {
		snapshot = *req
	}
	n.mu.Unlock()
	if !ok {
		return map[string]any{"ok": false, "error": "未找到该 request_id，先跑 action=list 采集"}, nil
	}
	out := map[string]any{"ok": true, "request": snapshot.detail()}
	includeBody, _ := args["include_body"].(bool)
	includePost, _ := args["include_post_data"].(bool)
	if includeBody {
		if body, err := n.fetchResponseBody(ctx, svc, id); err == nil {
			out["response_body"] = body
		} else {
			out["response_body_error"] = err.Error()
		}
	}
	if includePost {
		if data, err := n.fetchPostData(ctx, svc, id); err == nil {
			out["post_data"] = data
		} else {
			out["post_data_error"] = err.Error()
		}
	}
	return out, nil
}

// search matches a pattern against url, request payload and response payload.
// Payload search is opt-in because each hit costs a CDP round-trip.
func (n *NetworkTool) search(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	pattern := str(args, "pattern")
	if pattern == "" {
		return map[string]any{"ok": false, "error": "pattern 必填"}, nil
	}
	scope := strings.ToLower(strings.TrimSpace(str(args, "scope")))
	if scope == "" {
		scope = "url"
	}
	useRegex, _ := args["regex"].(bool)
	var re *regexp.Regexp
	if useRegex {
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return map[string]any{"ok": false, "error": "正则无效: " + err.Error()}, nil
		}
		re = compiled
	}
	matches := func(text string) bool {
		if re != nil {
			return re.MatchString(text)
		}
		return strings.Contains(text, pattern)
	}
	conn := svc.current()
	if conn != nil {
		n.collect(ctx, conn)
	}
	n.mu.Lock()
	reqs := make([]*netRequest, 0, len(n.requests))
	for _, r := range n.requests {
		reqs = append(reqs, r)
	}
	n.mu.Unlock()
	limit := integer(args, "limit")
	if limit < 1 || limit > 100 {
		limit = 20
	}
	results := []any{}
	for _, r := range reqs {
		if len(results) >= limit {
			break
		}
		hit := false
		where := []string{}
		if scope == "url" || scope == "all" {
			if matches(r.URL) {
				hit = true
				where = append(where, "url")
			}
		}
		if scope == "request" || scope == "all" {
			text := r.PostData
			if text == "" && scope == "request" {
				if data, err := n.fetchPostData(ctx, svc, r.ID); err == nil {
					text = data
				}
			}
			if text != "" && matches(text) {
				hit = true
				where = append(where, "request")
			}
		}
		if scope == "response" || scope == "all" {
			body, err := n.fetchResponseBody(ctx, svc, r.ID)
			if err == nil && matches(body) {
				hit = true
				where = append(where, "response")
			}
		}
		if hit {
			row := r.summary()
			row["matched_in"] = where
			results = append(results, row)
		}
	}
	return map[string]any{"ok": true, "count": len(results), "scope": scope,
		"regex": useRegex, "items": results,
		"note": "scope=url|request|response|all；请求/响应包搜索会逐个向运行时取 body，数量受 limit 限制"}, nil
}

func (n *NetworkTool) fetchResponseBody(ctx context.Context, svc *Service, id string) (string, error) {
	result, err := sendDebugger(ctx, svc, "Network.getResponseBody", map[string]any{"requestId": id})
	if err != nil {
		return "", err
	}
	body, _ := result["body"].(string)
	if base64, _ := result["base64Encoded"].(bool); base64 {
		return body + " (base64)", nil
	}
	return body, nil
}

func (n *NetworkTool) fetchPostData(ctx context.Context, svc *Service, id string) (string, error) {
	result, err := sendDebugger(ctx, svc, "Network.getRequestPostData", map[string]any{"requestId": id})
	if err != nil {
		return "", err
	}
	data, _ := result["postData"].(string)
	return data, nil
}

func (r *netRequest) duration() time.Duration {
	if r.FinishedAt.IsZero() {
		return 0
	}
	return r.FinishedAt.Sub(r.StartedAt)
}

func (r *netRequest) summary() map[string]any {
	row := map[string]any{
		"request_id": r.ID, "method": r.Method, "url": r.URL,
		"type": r.ResourceType, "status": r.Status,
		"finished": !r.FinishedAt.IsZero(), "failed": r.Failed,
	}
	if r.EncodedBytes > 0 {
		row["bytes"] = r.EncodedBytes
	}
	if d := r.duration(); d > 0 {
		row["duration_ms"] = d.Milliseconds()
	}
	return row
}

func (r *netRequest) detail() map[string]any {
	out := r.summary()
	if r.StatusText != "" {
		out["status_text"] = r.StatusText
	}
	if r.MimeType != "" {
		out["mime_type"] = r.MimeType
	}
	if len(r.RequestHeaders) > 0 {
		out["request_headers"] = r.RequestHeaders
	}
	if len(r.ResponseHeaders) > 0 {
		out["response_headers"] = r.ResponseHeaders
	}
	if r.PostData != "" {
		out["post_data"] = r.PostData
	}
	if r.ErrorText != "" {
		out["error"] = r.ErrorText
	}
	return out
}
