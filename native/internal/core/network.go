package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	policy   cachePolicy
	wsURLs   map[string]string // webSocket requestId -> url
	wsPending []netdb.WSFrame
}

func newNetworkTool() *NetworkTool {
	return &NetworkTool{active: map[string]*netdb.Record{}, bodyCh: make(chan string, 512),
		policy: defaultCachePolicy(), wsURLs: map[string]string{}}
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
	case "body":
		return n.body(ctx, svc, store, args)
	case "diff":
		return n.diff(ctx, store, args)
	case "config":
		return n.config(args), nil
	case "ws":
		return n.ws(ctx, svc, store, args)
	case "clear":
		// Explicit all=true wipes every captured request and WebSocket frame.
		// Search results are a cache and survive, so they stay reusable.
		if all, _ := args["all"].(bool); all {
			deleted, err := store.ClearAll(ctx)
			if err != nil {
				return map[string]any{"ok": false, "error": err.Error()}, nil
			}
			return map[string]any{"ok": true, "deleted": deleted, "scope": "all",
				"note": "已清空全部抓包与 WebSocket 帧；搜索结果缓存保留"}, nil
		}
		appid := sessionOr(args, n.appid)
		session := str(args, "session_id")
		if appid == "" && session == "" {
			return map[string]any{"ok": false,
				"error": "clear 需要 appid 或 session_id；要清空全部请显式传 all=true"}, nil
		}
		deleted, err := store.Clear(ctx, appid, session)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "deleted": deleted, "appid": appid, "session_id": session}, nil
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
				"Network.loadingFinished", "Network.loadingFailed",
				"Network.webSocketCreated", "Network.webSocketFrameSent",
				"Network.webSocketFrameReceived", "Network.webSocketClosed"},
			Limit: 200, Since: since, WaitMS: 0, MaxBytes: 60000,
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
			method, _ := ev["method"].(string)
			if strings.HasPrefix(method, "Network.webSocket") {
				n.handleWS(ev)
				continue
			}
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
		// Persist any WebSocket frames captured above (outside the lock).
		n.flushWS(ctx, store)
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
				rec.ReqBody = []byte(pd)
				rec.ReqKind = bodyKind(rec.ReqBody, firstHeader(rec.RequestHeaders, "content-type"))
				rec.ReqSize = int64(len(rec.ReqBody))
			}
			// postDataEntries carries base64-encoded chunks, which is the only
			// way to recover binary request bodies that postData mangles.
			if entries, ok := r["postDataEntries"].([]any); ok {
				if raw := joinPostDataEntries(entries); len(raw) > 0 {
					rec.ReqBody = raw
					rec.ReqKind = bodyKind(raw, firstHeader(rec.RequestHeaders, "content-type"))
					rec.ReqSize = int64(len(raw))
					if rec.PostData == "" {
						rec.PostData = string(raw)
					}
				}
			}
		}
		if t, ok := params["type"].(string); ok {
			rec.ResourceType = t
		}
		// A redirect reuses the requestId; count how many times it restarted.
		if _, ok := params["redirectResponse"]; ok && rec.URL != "" {
			rec.RedirectIndex++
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
		if n.shouldCacheBodyFor(rec) {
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
	// Writes are batched; wait for the queue to drain so a just-captured
	// request is visible in this same call.
	store.Flush(2 * time.Second)
	q := netdb.Query{
		SessionID:      session,
		AppID:          appid,
		URLRegex:       str(args, "url_regex"),
		URLContains:    str(args, "url_contains"),
		Method:         str(args, "method"),
		Type:           str(args, "type"),
		StatusMin:      integer(args, "status_min"),
		OnlyFailed:     boolArg(args, "only_failed"),
		SinceMS:        int64(integer(args, "since_ms")),
		UntilMS:        int64(integer(args, "until_ms")),
		HeaderContains: str(args, "header_contains"),
		Intercepted:    boolArg(args, "intercepted"),
		SortBy:         str(args, "sort_by"),
		Desc:           strings.EqualFold(str(args, "order"), "desc"),
		Offset:         integer(args, "offset"),
		Limit:          integer(args, "limit"),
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
	next := q.Offset + len(records)
	if next > total {
		next = total
	}
	return map[string]any{"ok": true, "total": total, "offset": q.Offset, "limit": q.Limit,
		"next_offset": next, "items": items, "dropped": store.Dropped(), "written": store.Written(),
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
		if body, isBase64, err := n.fetchResponseBodyRaw(ctx, svc, id); err == nil {
			rec.Body = body
			rec.BodyKind = bodyKind(body, rec.MimeType)
			if isBase64 && rec.BodyKind == "text" {
				rec.BodyKind = "binary"
			}
			rec.BodySize = int64(len(rec.Body))
			store.Enqueue(rec) // cache the body in SQLite for later searches
		} else {
			out["response_body_error"] = err.Error()
		}
	}
	if includeBody {
		out["response_body"] = previewBody(rec.Body, rec.MimeType, rec.BodyKind, 256, 256)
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

// cachePolicy controls background response body capture.
type cachePolicy struct {
	enabled  bool
	maxBytes int64
	types    []string // lowercase content-type substrings; empty means all
}

func (p cachePolicy) allows(rec *netdb.Record) bool {
	if !p.enabled || rec == nil {
		return false
	}
	if p.maxBytes > 0 && rec.Bytes > p.maxBytes {
		return false
	}
	if len(p.types) == 0 {
		return true
	}
	mime := strings.ToLower(rec.MimeType)
	for _, t := range p.types {
		if strings.Contains(mime, t) {
			return true
		}
	}
	return false
}

func defaultCachePolicy() cachePolicy {
	return cachePolicy{enabled: true, maxBytes: 8 * 1024 * 1024}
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
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			rec, err := store.Get(ctx, id)
			if err != nil || len(rec.Body) > 0 {
				return
			}
			body, isBase64, err := n.fetchResponseBodyRaw(ctx, svc, id)
			if err != nil {
				return
			}
			if len(body) > 8*1024*1024 {
				body = body[:8*1024*1024]
				rec.BodyTruncated = true
			}
			rec.Body = body
			rec.BodyKind = bodyKind(body, rec.MimeType)
			rec.BodySize = int64(len(body))
			if isBase64 && rec.BodyKind == "text" {
				rec.BodyKind = "binary"
			}
			store.Enqueue(rec)
			n.caching.Add(1)
		}(id)
	}
}

// fetchResponseBodyRaw returns bytes and whether the runtime reported base64.
func (n *NetworkTool) fetchResponseBodyRaw(ctx context.Context, svc *Service, id string) ([]byte, bool, error) {
	result, err := sendDebugger(ctx, svc, "Network.getResponseBody", map[string]any{"requestId": id})
	if err != nil {
		return nil, false, err
	}
	body, _ := result["body"].(string)
	isBase64, _ := result["base64Encoded"].(bool)
	if isBase64 {
		decoded, derr := base64Decode(body)
		if derr != nil {
			return []byte(body), true, nil
		}
		return decoded, true, nil
	}
	return []byte(body), false, nil
}

// body returns a byte range, a line range, or a head/tail preview of one side
// of a request. Binary payloads are rendered as hex so nothing is hidden.
func (n *NetworkTool) body(ctx context.Context, svc *Service, store *netdb.Store, args map[string]any) (any, error) {
	id := strings.TrimSpace(str(args, "request_id"))
	if id == "" {
		return map[string]any{"ok": false, "error": "request_id 必填（从 list/search 获取）"}, nil
	}
	side := strings.ToLower(strings.TrimSpace(str(args, "side")))
	if side == "" {
		side = "response"
	}
	if side != "request" && side != "response" {
		return map[string]any{"ok": false, "error": "side 只能是 request 或 response"}, nil
	}
	if conn := svc.current(); conn != nil {
		n.collect(ctx, conn, store, n.session)
	}
	store.Flush(2 * time.Second)
	rec, err := store.Get(ctx, id)
	if err != nil {
		return map[string]any{"ok": false, "error": "未找到该 request_id: " + err.Error()}, nil
	}
	data := rec.Body
	mime := rec.MimeType
	kind := rec.BodyKind
	truncated := rec.BodyTruncated
	if side == "request" {
		data = rec.ReqBody
		mime = firstHeader(rec.RequestHeaders, "content-type")
		kind = rec.ReqKind
		truncated = rec.ReqTruncated
	}
	// Fetch lazily when this side was not cached yet.
	if len(data) == 0 {
		if side == "response" {
			if raw, ferr := n.fetchResponseBody(ctx, svc, id); ferr == nil {
				data = []byte(raw)
			}
		} else if rec.PostData != "" {
			data = []byte(rec.PostData)
		}
	}
	if len(data) == 0 {
		return map[string]any{"ok": false, "error": "该侧没有可用的 body（未响应、未缓存或运行时已释放）",
			"request_id": id, "side": side, "truncated": truncated}, nil
	}
	if kind == "" {
		kind = bodyKind(data, mime)
	}
	out := map[string]any{"ok": true, "request_id": id, "side": side, "kind": kind,
		"size": len(data), "truncated": truncated}
	if mime != "" {
		out["content_type"] = mime
	}
	if magic := magicOf(data); magic != "" {
		out["magic"] = magic
	}

	// Line range mode (text only).
	if lines, ok := args["lines"].([]any); ok && len(lines) == 2 {
		start := intValue(lines[0])
		end := intValue(lines[1])
		pretty := boolArg(args, "pretty")
		text, hasMore, err := sliceByLines(data, start, end, pretty)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		out["lines"] = []any{start, end}
		out["pretty"] = pretty
		out["content"] = text
		out["has_more"] = hasMore
		return out, nil
	}

	// Byte range mode.
	if _, ok := args["offset"]; ok {
		offset := integer(args, "offset")
		length := integer(args, "length")
		if length < 1 || length > 1024*1024 {
			length = 4096
		}
		chunk, hasMore := sliceByBytes(data, offset, length)
		out["offset"] = offset
		out["length"] = len(chunk)
		out["has_more"] = hasMore
		if kind == "text" {
			out["content"] = string(chunk)
		} else {
			out["hex"] = hexLines(chunk, offset)
		}
		return out, nil
	}

	// Default: head/tail preview.
	for k, v := range previewBody(data, mime, kind, 128, 128) {
		out[k] = v
	}
	return out, nil
}

// firstHeader looks up a header value from the stored JSON header map.
func firstHeader(headersJSON, name string) string {
	if headersJSON == "" {
		return ""
	}
	var headers map[string]any
	if err := jsonUnmarshal(headersJSON, &headers); err != nil {
		return ""
	}
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

func jsonUnmarshal(text string, out any) error {
	return json.Unmarshal([]byte(text), out)
}

// joinPostDataEntries decodes request.postDataEntries (base64 chunks) back into
// raw bytes. Each entry is {bytes: "<base64>"}.
func joinPostDataEntries(entries []any) []byte {
	var out []byte
	for _, item := range entries {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		encoded, _ := entry["bytes"].(string)
		if encoded == "" {
			continue
		}
		if raw, err := base64.StdEncoding.DecodeString(encoded); err == nil {
			out = append(out, raw...)
		}
	}
	return out
}

func base64Decode(text string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(text)
}

// config reads or updates the background body cache policy.
func (n *NetworkTool) config(args map[string]any) map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	if v, ok := args["cache_body"]; ok {
		n.policy.enabled = v == true
	}
	if v, ok := args["cache_max_bytes"]; ok {
		n.policy.maxBytes = int64(intValue(v))
	}
	if list, ok := args["cache_types"].([]any); ok {
		types := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok && s != "" {
				types = append(types, strings.ToLower(s))
			}
		}
		n.policy.types = types
	}
	return map[string]any{"ok": true, "cache_body": n.policy.enabled,
		"cache_max_bytes": n.policy.maxBytes, "cache_types": n.policy.types,
		"cached_bodies": n.caching.Load(),
		"note": "cache_types 为空表示缓存所有类型；只影响后台自动缓存，get?include_body 仍可按需抓取"}
}

// shouldCacheBodyFor applies the live policy.
func (n *NetworkTool) shouldCacheBodyFor(rec *netdb.Record) bool {
	n.mu.Lock()
	policy := n.policy
	n.mu.Unlock()
	return policy.allows(rec)
}

// handleWS turns WebSocket events into pending frames. Caller holds n.mu.
func (n *NetworkTool) handleWS(ev map[string]any) {
	method, _ := ev["method"].(string)
	params, _ := ev["params"].(map[string]any)
	if params == nil {
		return
	}
	id, _ := params["requestId"].(string)
	if id == "" {
		return
	}
	switch method {
	case "Network.webSocketCreated":
		if url, ok := params["url"].(string); ok {
			n.wsURLs[id] = url
		}
	case "Network.webSocketFrameSent", "Network.webSocketFrameReceived":
		resp, _ := params["response"].(map[string]any)
		if resp == nil {
			return
		}
		direction := "sent"
		if method == "Network.webSocketFrameReceived" {
			direction = "received"
		}
		opcode := intValue(resp["opcode"])
		payload, _ := resp["payloadData"].(string)
		var raw []byte
		// Binary frames (opcode 2) arrive base64-encoded.
		if opcode == 2 {
			if decoded, err := base64Decode(payload); err == nil {
				raw = decoded
			} else {
				raw = []byte(payload)
			}
		} else {
			raw = []byte(payload)
		}
		n.wsPending = append(n.wsPending, netdb.WSFrame{
			RequestID: id, URL: n.wsURLs[id], Direction: direction,
			Opcode: opcode, Payload: raw, TSMS: time.Now().UnixMilli(),
		})
	}
}

// flushWS writes pending frames through the store.
func (n *NetworkTool) flushWS(ctx context.Context, store *netdb.Store) {
	n.mu.Lock()
	frames := n.wsPending
	n.wsPending = nil
	n.mu.Unlock()
	for _, f := range frames {
		_ = store.AddWSFrame(ctx, f)
	}
}

// ws lists captured WebSocket frames.
func (n *NetworkTool) ws(ctx context.Context, svc *Service, store *netdb.Store, args map[string]any) (any, error) {
	id := strings.TrimSpace(str(args, "request_id"))
	url := strings.TrimSpace(str(args, "url"))
	if id == "" && url == "" {
		return map[string]any{"ok": false, "error": "需要 request_id 或 url"}, nil
	}
	if conn := svc.current(); conn != nil {
		n.collect(ctx, conn, store, n.session)
	}
	limit := integer(args, "limit")
	includePayload := boolArg(args, "include_payload")
	frames, err := store.ListWSFrames(ctx, id, url, limit, includePayload)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	items := make([]any, 0, len(frames))
	for _, f := range frames {
		row := map[string]any{"request_id": f.RequestID, "url": f.URL,
			"direction": f.Direction, "opcode": f.Opcode, "size": f.Size, "ts_ms": f.TSMS}
		if includePayload {
			if isTextPayload(f.Opcode) {
				row["payload"] = string(f.Payload)
			} else {
				row["payload_hex"] = hexLines(f.Payload, 0)
			}
		}
		items = append(items, row)
	}
	return map[string]any{"ok": true, "count": len(items), "frames": items,
		"note": "opcode 1=text，2=binary；binary 未 include_payload 时只给大小"}, nil
}

// isTextPayload reports whether the frame opcode carries UTF-8 text.
func isTextPayload(opcode int) bool {
	return opcode == 1 || opcode == 0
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
	if r.Intercepted {
		row["intercepted"] = true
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
	// Symmetric body metadata so callers can see both sides without fetching.
	out["request_body"] = bodyMeta(r.ReqKind, r.ReqSize, r.ReqTruncated, r.ReqFile != "")
	out["response_body"] = bodyMeta(r.BodyKind, r.BodySize, r.BodyTruncated, r.BodyFile != "")
	out["redirect_index"] = r.RedirectIndex
	return out
}

func bodyMeta(kind string, size int64, truncated, external bool) map[string]any {
	if kind == "" && size == 0 {
		return map[string]any{"kind": "none"}
	}
	if kind == "" {
		kind = "unknown"
	}
	return map[string]any{"kind": kind, "size": size, "truncated": truncated, "external": external}
}
