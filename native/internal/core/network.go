package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wmpfworkbench/internal/cdp"
	"wmpfworkbench/internal/netdb"
)

// NetworkTool captures CDP Network.* events and persists them through netdb.
// Only in-flight requests are kept in memory for event merging; completed
// history lives in SQLite so it survives restarts and queries stay fast.
type NetworkTool struct {
	mu       sync.Mutex
	connKey  string
	cursor   string
	started  bool
	enabled  bool
	session  string
	appid    string
	active   map[string]*netdb.Record
	bodyCh   chan string
	bodyOnce sync.Once
	caching  atomic.Uint64
}

func newNetworkTool() *NetworkTool {
	return &NetworkTool{active: map[string]*netdb.Record{}, bodyCh: make(chan string, 512)}
}

func (n *NetworkTool) resetFor(conn *cdp.Session) {
	key := ""
	if conn != nil {
		key = keyOf(conn)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.connKey != key {
		n.connKey = key
		n.cursor, n.started, n.enabled = "", false, false
		n.active = map[string]*netdb.Record{}
	}
}

func keyOf(conn *cdp.Session) string {
	if conn == nil {
		return ""
	}
	return fmt.Sprintf("%p", conn)
}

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

func (n *NetworkTool) Call(ctx context.Context, svc *Service, args map[string]any) (any, error) {
	conn := svc.current()
	if conn == nil {
		return map[string]any{"ok": false, "code": "not_connected", "error": "先调用 cdp_connect"}, nil
	}
	store := svc.networkStore()
	if store == nil {
		return map[string]any{"ok": false, "error": "网络数据库未初始化"}, nil
	}
	n.resetFor(conn)
	n.session, n.appid = svc.activeLaunch()
	n.bodyOnce.Do(func() { go n.bodyWorker(svc, store) })
	if err := n.ensureEnabled(ctx, svc); err != nil {
		return map[string]any{"ok": false, "error": "Network.enable 失败: " + err.Error()}, nil
	}
	action := strings.TrimSpace(str(args, "action"))
	if action == "" {
		action = "list"
	}
	switch action {
	case "list":
		return n.list(ctx, conn, store, args)
	case "get":
		return n.get(ctx, svc, store, args)
	case "search":
		return n.search(ctx, svc, store, args)
	case "clear":
		appid := sessionOr(args, n.appid)
		session := str(args, "session_id")
		if appid == "" && session == "" {
			return map[string]any{"ok": false, "error": "clear 需要 appid 或 session_id，避免误删全部；要清空请显式传 appid"}, nil
		}
		n, err := store.Clear(ctx, appid, session)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "deleted": n, "appid": appid, "session_id": session}, nil
	case "delete":
		id := strings.TrimSpace(str(args, "request_id"))
		if id == "" {
			return map[string]any{"ok": false, "error": "request_id 必填"}, nil
		}
		if err := store.Delete(ctx, id); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "deleted": id}, nil
	default:
		return map[string]any{"ok": false, "error": "未知 action: " + action}, nil
	}
}

// collect drains new Network.* events into the active map and the database.
func (n *NetworkTool) collect(ctx context.Context, conn *cdp.Session, store *netdb.Store, session string) {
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
			if err == nil {
				n.mu.Lock()
				n.cursor = page.NextCursor
				n.started = true
				n.mu.Unlock()
			}
			return
		}
		var snapshots []*netdb.Record
		n.mu.Lock()
		for _, ev := range page.Events {
			if rec := n.applyLocked(ev, session, n.appid); rec != nil {
				snapshots = append(snapshots, rec)
			}
		}
		n.cursor = page.NextCursor
		n.started = true
		n.mu.Unlock()
		for _, rec := range snapshots {
			store.Enqueue(rec)
		}
		if !page.HasMore {
			return
		}
	}
}

func (n *NetworkTool) applyLocked(ev map[string]any, session, appid string) *netdb.Record {
	method, _ := ev["method"].(string)
	params, _ := ev["params"].(map[string]any)
	if params == nil {
		return nil
	}
	id, _ := params["requestId"].(string)
	if id == "" {
		return nil
	}
	rec, ok := n.active[id]
	if !ok {
		rec = &netdb.Record{RequestID: id, SessionID: session, AppID: appid}
		n.active[id] = rec
	}
	now := time.Now().UnixMilli()
	switch method {
	case "Network.requestWillBeSent":
		if r, ok := params["request"].(map[string]any); ok {
			rec.URL, _ = r["url"].(string)
			rec.Method, _ = r["method"].(string)
			rec.RequestHeaders = netdb.HeadersJSON(r["headers"])
			if pd, ok := r["postData"].(string); ok {
				rec.PostData = pd
			}
		}
		if t, ok := params["type"].(string); ok {
			rec.ResourceType = t
		}
		rec.StartedMS = now
	case "Network.responseReceived":
		if r, ok := params["response"].(map[string]any); ok {
			if s, ok := r["status"].(float64); ok {
				rec.Status = int(s)
			}
			rec.StatusText, _ = r["statusText"].(string)
			rec.MimeType, _ = r["mimeType"].(string)
			rec.ResponseHeaders = netdb.HeadersJSON(r["headers"])
		}
		if t, ok := params["type"].(string); ok {
			rec.ResourceType = t
		}
	case "Network.loadingFinished":
		if b, ok := params["encodedDataLength"].(float64); ok {
			rec.Bytes = int64(b)
		}
		rec.FinishedMS = now
		rec.DurationMS = rec.FinishedMS - rec.StartedMS
		delete(n.active, id)
		if shouldCacheBody(rec) {
			select {
			case n.bodyCh <- id:
			default:
			}
		}
	case "Network.loadingFailed":
		rec.Failed = true
		rec.ErrorText, _ = params["errorText"].(string)
		rec.FinishedMS = now
		rec.DurationMS = rec.FinishedMS - rec.StartedMS
		delete(n.active, id)
	}
	snapshot := *rec
	return &snapshot
}

func (n *NetworkTool) list(ctx context.Context, conn *cdp.Session, store *netdb.Store, args map[string]any) (any, error) {
	session := str(args, "session_id")
	if session == "" {
		session = n.session
	}
	appid := str(args, "appid")
	if appid == "" {
		appid = n.appid
	}
	n.collect(ctx, conn, store, session)
	q := netdb.Query{
		SessionID:   session,
		AppID:       appid,
		URLRegex:    str(args, "url_regex"),
		URLContains: str(args, "url_contains"),
		Method:      str(args, "method"),
		Type:        str(args, "type"),
		StatusMin:   integer(args, "status_min"),
		OnlyFailed:  boolArg(args, "only_failed"),
		SortBy:      str(args, "sort_by"),
		Desc:        strings.EqualFold(str(args, "order"), "desc"),
		Offset:      integer(args, "offset"),
		Limit:       integer(args, "limit"),
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	if q.Limit < 1 || q.Limit > 1000 {
		q.Limit = 100
	}
	records, total, err := store.List(ctx, q)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	items := make([]any, 0, len(records))
	for i := range records {
		items = append(items, recordSummary(&records[i]))
	}
	return map[string]any{"ok": true, "total": total, "offset": q.Offset, "limit": q.Limit,
		"items": items, "dropped": store.Dropped(), "written": store.Written(),
		"storage": "sqlite", "note": "记录持久化在 data/desktop/network.db；dropped 为写入队列满时丢弃的数量"}, nil
}

func (n *NetworkTool) get(ctx context.Context, svc *Service, store *netdb.Store, args map[string]any) (any, error) {
	id := strings.TrimSpace(str(args, "request_id"))
	if id == "" {
		return map[string]any{"ok": false, "error": "request_id 必填（从 list/search 获取）"}, nil
	}
	// Pull any new events first so a just-finished request is visible.
	if conn := svc.current(); conn != nil {
		n.collect(ctx, conn, store, n.session)
	}
	store.Flush(2 * time.Second)
	rec, err := store.Get(ctx, id)
	if err != nil {
		return map[string]any{"ok": false, "error": "未找到该 request_id: " + err.Error()}, nil
	}
	out := map[string]any{"ok": true, "request": recordDetail(rec)}
	includeBody := boolArg(args, "include_body")
	if includeBody && len(rec.Body) == 0 {
		if body, err := n.fetchResponseBody(ctx, svc, id); err == nil {
			rec.Body = []byte(body)
			store.Enqueue(rec) // cache the body in SQLite for later searches
		} else {
			out["response_body_error"] = err.Error()
		}
	}
	if includeBody {
		out["response_body"] = string(rec.Body)
	}
	if boolArg(args, "include_post_data") && rec.PostData == "" {
		if data, err := n.fetchPostData(ctx, svc, id); err == nil {
			rec.PostData = data
			store.Enqueue(rec)
			out["post_data"] = data
		} else {
			out["post_data_error"] = err.Error()
		}
	}
	return out, nil
}

func (n *NetworkTool) search(ctx context.Context, svc *Service, store *netdb.Store, args map[string]any) (any, error) {
	pattern := str(args, "pattern")
	if pattern == "" {
		return map[string]any{"ok": false, "error": "pattern 必填"}, nil
	}
	scope := strings.ToLower(strings.TrimSpace(str(args, "scope")))
	if scope == "" {
		scope = "url"
	}
	switch scope {
	case "url", "request", "response", "all":
	default:
		return map[string]any{"ok": false, "error": "scope 只能是 url/request/response/all"}, nil
	}
	limit := integer(args, "limit")
	if limit < 1 || limit > 100 {
		limit = 20
	}
	if conn := svc.current(); conn != nil {
		n.collect(ctx, conn, store, sessionOr(args, n.session))
	}
	store.Flush(2 * time.Second)
	appid := sessionOr(args, n.appid)
	records, err := store.Search(ctx, sessionOr(args, n.session), appid, pattern, scope,
		boolArg(args, "regex"), limit)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	items := make([]any, 0, len(records))
	for i := range records {
		items = append(items, recordSummary(&records[i]))
	}
	return map[string]any{"ok": true, "count": len(items), "scope": scope,
		"regex": boolArg(args, "regex"), "items": items,
		"note": "response 搜索只覆盖已缓存响应体的请求；用 get?include_body=true 先缓存"}, nil
}

// shouldCacheBody limits background body capture to small textual payloads so
// response-body search works without pulling megabytes off the wire.
func shouldCacheBody(rec *netdb.Record) bool {
	if rec == nil || rec.Bytes > 512*1024 {
		return false
	}
	mime := strings.ToLower(rec.MimeType)
	for _, key := range []string{"json", "text", "javascript", "xml", "html", "x-www-form-urlencoded"} {
		if strings.Contains(mime, key) {
			return true
		}
	}
	return false
}

// bodyWorker caches response bodies in the background with bounded concurrency.
func (n *NetworkTool) bodyWorker(svc *Service, store *netdb.Store) {
	sem := make(chan struct{}, 2)
	for id := range n.bodyCh {
		if svc.current() == nil {
			continue
		}
		sem <- struct{}{}
		go func(id string) {
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rec, err := store.Get(ctx, id)
			if err != nil || len(rec.Body) > 0 {
				return
			}
			body, err := n.fetchResponseBody(ctx, svc, id)
			if err != nil || len(body) > 512*1024 {
				return
			}
			rec.Body = []byte(body)
			store.Enqueue(rec)
			n.caching.Add(1)
		}(id)
	}
}

func (n *NetworkTool) fetchResponseBody(ctx context.Context, svc *Service, id string) (string, error) {
	result, err := sendDebugger(ctx, svc, "Network.getResponseBody", map[string]any{"requestId": id})
	if err != nil {
		return "", err
	}
	body, _ := result["body"].(string)
	if b64, _ := result["base64Encoded"].(bool); b64 {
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

func boolArg(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}

func sessionOr(args map[string]any, fallback string) string {
	if s := strings.TrimSpace(str(args, "session_id")); s != "" {
		return s
	}
	return fallback
}

func recordSummary(r *netdb.Record) map[string]any {
	row := map[string]any{
		"request_id": r.RequestID, "method": r.Method, "url": r.URL,
		"type": r.ResourceType, "status": r.Status,
		"finished": r.FinishedMS > 0, "failed": r.Failed,
	}
	if r.Bytes > 0 {
		row["bytes"] = r.Bytes
	}
	if r.DurationMS > 0 {
		row["duration_ms"] = r.DurationMS
	}
	if r.StartedMS > 0 {
		row["started_ms"] = r.StartedMS
	}
	return row
}

func recordDetail(r *netdb.Record) map[string]any {
	out := recordSummary(r)
	if r.StatusText != "" {
		out["status_text"] = r.StatusText
	}
	if r.MimeType != "" {
		out["mime_type"] = r.MimeType
	}
	if r.RequestHeaders != "" {
		out["request_headers"] = r.RequestHeaders
	}
	if r.ResponseHeaders != "" {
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
