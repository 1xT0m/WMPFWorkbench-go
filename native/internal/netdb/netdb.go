// Package netdb stores captured network requests in SQLite for fast, durable
// querying. Writes go through a single batching writer so the CDP event path
// never blocks on disk, while reads use a separate WAL connection pool so they
// are not serialised behind writes.
package netdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// Record is one captured request/response pair.
type Record struct {
	RequestID       string `json:"request_id"`
	SessionID       string `json:"session_id"`
	AppID           string `json:"appid"`
	URL             string `json:"url"`
	Method          string `json:"method"`
	ResourceType    string `json:"type"`
	Status          int    `json:"status"`
	StatusText      string `json:"status_text,omitempty"`
	MimeType        string `json:"mime_type,omitempty"`
	StartedMS       int64  `json:"started_ms"`
	FinishedMS      int64  `json:"finished_ms"`
	DurationMS      int64  `json:"duration_ms"`
	Bytes           int64  `json:"bytes"`
	Failed          bool   `json:"failed"`
	ErrorText       string `json:"error_text,omitempty"`
	PostData        string `json:"post_data,omitempty"`
	RequestHeaders  string `json:"-"`
	ResponseHeaders string `json:"-"`
	Body            []byte `json:"-"`
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS requests (
  request_id       TEXT PRIMARY KEY,
  session_id       TEXT NOT NULL,
  appid            TEXT NOT NULL DEFAULT '',
  url              TEXT NOT NULL,
  method           TEXT,
  resource_type    TEXT,
  status           INTEGER,
  status_text      TEXT,
  mime_type        TEXT,
  started_ms       INTEGER,
  finished_ms      INTEGER,
  duration_ms      INTEGER,
  bytes            INTEGER,
  failed           INTEGER DEFAULT 0,
  error_text       TEXT,
  post_data        TEXT,
  request_headers  TEXT,
  response_headers TEXT,
  body             BLOB
);
CREATE INDEX IF NOT EXISTS idx_req_started ON requests(session_id, started_ms DESC);
CREATE INDEX IF NOT EXISTS idx_req_appid_started ON requests(appid, started_ms DESC);
CREATE INDEX IF NOT EXISTS idx_req_url     ON requests(session_id, url);
CREATE INDEX IF NOT EXISTS idx_req_status  ON requests(session_id, status);
CREATE INDEX IF NOT EXISTS idx_req_method  ON requests(session_id, method);
`

// Store owns two pools over the same file: one for writes, several for reads.
type Store struct {
	write *sql.DB
	read  *sql.DB
	ch    chan *Record
	done  chan struct{}
	once  sync.Once
	wg    sync.WaitGroup

	dropped atomic.Uint64
	written atomic.Uint64
}

// Open creates the database and starts the batching writer.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	write, err := openPool(path, 1)
	if err != nil {
		return nil, err
	}
	read, err := openPool(path, 4)
	if err != nil {
		_ = write.Close()
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := write.ExecContext(ctx, schemaSQL); err != nil {
		_ = write.Close()
		_ = read.Close()
		return nil, err
	}
	// Older databases predate the appid column; add it without losing data.
	_, _ = write.ExecContext(ctx, "ALTER TABLE requests ADD COLUMN appid TEXT NOT NULL DEFAULT ''")
	s := &Store{write: write, read: read, ch: make(chan *Record, 4096), done: make(chan struct{})}
	s.wg.Add(1)
	go s.loop()
	return s, nil
}

func openPool(path string, maxConns int) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pragmas := []string{
		"PRAGMA busy_timeout=5000",
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA cache_size=-32000",
		"PRAGMA temp_store=MEMORY",
		"PRAGMA mmap_size=268435456",
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return db, nil
}

// Enqueue never blocks: when the buffer is full the record is dropped and
// counted, which keeps the CDP event path responsive under bursty traffic.
func (s *Store) Enqueue(r *Record) {
	if r == nil || r.RequestID == "" {
		return
	}
	select {
	case s.ch <- r:
	default:
		s.dropped.Add(1)
	}
}

func (s *Store) Dropped() uint64 { return s.dropped.Load() }
func (s *Store) Written() uint64 { return s.written.Load() }

// loop merges events for the same request and flushes in batches.
func (s *Store) loop() {
	defer s.wg.Done()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	pending := map[string]*Record{}
	flush := func() {
		if len(pending) == 0 {
			return
		}
		s.flush(pending)
		pending = map[string]*Record{}
	}
	for {
		select {
		case r := <-s.ch:
			merge(pending, r)
			if len(pending) >= 200 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-s.done:
			for {
				select {
				case r := <-s.ch:
					merge(pending, r)
				default:
					flush()
					return
				}
			}
		}
	}
}

// merge keeps the most complete view of a request within one batch.
func merge(pending map[string]*Record, r *Record) {
	existing, ok := pending[r.RequestID]
	if !ok {
		copy := *r
		pending[r.RequestID] = &copy
		return
	}
	if r.URL != "" {
		existing.URL = r.URL
	}
	if r.Method != "" {
		existing.Method = r.Method
	}
	if r.ResourceType != "" {
		existing.ResourceType = r.ResourceType
	}
	if r.Status != 0 {
		existing.Status = r.Status
	}
	if r.StatusText != "" {
		existing.StatusText = r.StatusText
	}
	if r.MimeType != "" {
		existing.MimeType = r.MimeType
	}
	if r.StartedMS != 0 {
		existing.StartedMS = r.StartedMS
	}
	if r.FinishedMS != 0 {
		existing.FinishedMS = r.FinishedMS
	}
	if r.Bytes != 0 {
		existing.Bytes = r.Bytes
	}
	if r.Failed {
		existing.Failed = true
	}
	if r.ErrorText != "" {
		existing.ErrorText = r.ErrorText
	}
	if r.PostData != "" {
		existing.PostData = r.PostData
	}
	if r.RequestHeaders != "" {
		existing.RequestHeaders = r.RequestHeaders
	}
	if r.ResponseHeaders != "" {
		existing.ResponseHeaders = r.ResponseHeaders
	}
	if len(r.Body) > 0 {
		existing.Body = r.Body
	}
	existing.DurationMS = existing.FinishedMS - existing.StartedMS
	if existing.DurationMS < 0 {
		existing.DurationMS = 0
	}
}

func (s *Store) flush(pending map[string]*Record) {
	tx, err := s.write.Begin()
	if err != nil {
		s.dropped.Add(uint64(len(pending)))
		return
	}
	stmt, err := tx.Prepare(`INSERT INTO requests(
		request_id, session_id, appid, url, method, resource_type, status, status_text,
		mime_type, started_ms, finished_ms, duration_ms, bytes, failed, error_text,
		post_data, request_headers, response_headers, body
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(request_id) DO UPDATE SET
		appid=excluded.appid,
		url=excluded.url, method=excluded.method, resource_type=excluded.resource_type,
		status=excluded.status, status_text=excluded.status_text, mime_type=excluded.mime_type,
		started_ms=excluded.started_ms, finished_ms=excluded.finished_ms,
		duration_ms=excluded.duration_ms, bytes=excluded.bytes, failed=excluded.failed,
		error_text=excluded.error_text, post_data=excluded.post_data,
		request_headers=excluded.request_headers, response_headers=excluded.response_headers,
		body=excluded.body`)
	if err != nil {
		_ = tx.Rollback()
		s.dropped.Add(uint64(len(pending)))
		return
	}
	count := 0
	for _, r := range pending {
		if _, err := stmt.Exec(
			r.RequestID, r.SessionID, r.AppID, r.URL, r.Method, r.ResourceType, r.Status, r.StatusText,
			r.MimeType, r.StartedMS, r.FinishedMS, r.DurationMS, r.Bytes, boolInt(r.Failed),
			r.ErrorText, r.PostData, r.RequestHeaders, r.ResponseHeaders, r.Body,
		); err != nil {
			continue
		}
		count++
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		s.dropped.Add(uint64(count))
		return
	}
	s.written.Add(uint64(count))
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// Flush waits briefly for queued records to be written (used by tests and Close).
func (s *Store) Flush(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(s.ch) == 0 {
			time.Sleep(150 * time.Millisecond) // let the ticker fire one last batch
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *Store) Close() error {
	s.once.Do(func() {
		close(s.done)
		s.wg.Wait()
	})
	var err error
	if s.write != nil {
		err = s.write.Close()
	}
	if s.read != nil {
		if e := s.read.Close(); err == nil {
			err = e
		}
	}
	return err
}

// Query describes a list request.
type Query struct {
	SessionID   string
	AppID       string
	URLRegex    string
	URLContains string
	Method      string
	Type        string
	StatusMin   int
	OnlyFailed  bool
	SortBy      string
	Desc        bool
	Offset      int
	Limit       int
}

// List returns a page of records plus the total matching count.
func (s *Store) List(ctx context.Context, q Query) ([]Record, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if q.SessionID != "" {
		where = append(where, "session_id = ?")
		args = append(args, q.SessionID)
	}
	if q.AppID != "" {
		where = append(where, "appid = ?")
		args = append(args, q.AppID)
	}
	if q.URLContains != "" {
		where = append(where, "url LIKE ?")
		args = append(args, "%"+q.URLContains+"%")
	}
	if q.Method != "" {
		where = append(where, "method = ?")
		args = append(args, strings.ToUpper(q.Method))
	}
	if q.Type != "" {
		where = append(where, "resource_type = ?")
		args = append(args, q.Type)
	}
	if q.StatusMin > 0 {
		where = append(where, "status >= ?")
		args = append(args, q.StatusMin)
	}
	if q.OnlyFailed {
		where = append(where, "failed = 1")
	}
	clause := strings.Join(where, " AND ")

	var total int
	if err := s.read.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM requests WHERE "+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := orderClause(q.SortBy, q.Desc)
	query := "SELECT " + columns + " FROM requests WHERE " + clause + " " + order + " LIMIT ? OFFSET ?"
	args = append(args, q.Limit, q.Offset)
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, err := scanRecords(rows)
	if err != nil {
		return nil, 0, err
	}
	// Regex is applied after SQL narrows the set: SQLite has no regex operator.
	if q.URLRegex != "" {
		re, err := regexp.Compile(q.URLRegex)
		if err == nil {
			filtered := out[:0]
			for _, r := range out {
				if re.MatchString(r.URL) {
					filtered = append(filtered, r)
				}
			}
			out = filtered
		}
	}
	return out, total, nil
}

func orderClause(sortBy string, desc bool) string {
	dir := "ASC"
	if desc {
		dir = "DESC"
	}
	switch strings.ToLower(sortBy) {
	case "size":
		return "ORDER BY bytes " + dir
	case "status":
		return "ORDER BY status " + dir
	case "duration":
		return "ORDER BY duration_ms " + dir
	case "url":
		return "ORDER BY url " + dir
	default:
		return "ORDER BY started_ms " + dir
	}
}

const columns = `request_id, session_id, appid, url, method, resource_type, status, status_text,
	mime_type, started_ms, finished_ms, duration_ms, bytes, failed, error_text,
	post_data, request_headers, response_headers, body`

func scanRecords(rows *sql.Rows) ([]Record, error) {
	out := []Record{}
	for rows.Next() {
		var r Record
		var failed int
		var body []byte
		if err := rows.Scan(&r.RequestID, &r.SessionID, &r.AppID, &r.URL, &r.Method, &r.ResourceType,
			&r.Status, &r.StatusText, &r.MimeType, &r.StartedMS, &r.FinishedMS, &r.DurationMS,
			&r.Bytes, &failed, &r.ErrorText, &r.PostData, &r.RequestHeaders,
			&r.ResponseHeaders, &body); err != nil {
			return nil, err
		}
		r.Failed = failed != 0
		r.Body = body
		out = append(out, r)
	}
	return out, rows.Err()
}

// Get returns one record by id, including headers and body.
func (s *Store) Get(ctx context.Context, id string) (*Record, error) {
	row := s.read.QueryRowContext(ctx, "SELECT "+columns+" FROM requests WHERE request_id = ?", id)
	var r Record
	var failed int
	var body []byte
	if err := row.Scan(&r.RequestID, &r.SessionID, &r.AppID, &r.URL, &r.Method, &r.ResourceType,
		&r.Status, &r.StatusText, &r.MimeType, &r.StartedMS, &r.FinishedMS, &r.DurationMS,
		&r.Bytes, &failed, &r.ErrorText, &r.PostData, &r.RequestHeaders,
		&r.ResponseHeaders, &body); err != nil {
		return nil, err
	}
	r.Failed = failed != 0
	r.Body = body
	return &r, nil
}

// Search matches a pattern in the URL, request body or response body.
// Non-regex searches run entirely inside SQLite (LIKE), so large response
// bodies are never copied into Go memory; only matching rows come back.
// Regex searches read only the target column to keep memory bounded.
func (s *Store) Search(ctx context.Context, session, appid, pattern, scope string, useRegex bool, limit int) ([]Record, error) {
	base := []string{"1=1"}
	args := []any{}
	if session != "" {
		base = append(base, "session_id = ?")
		args = append(args, session)
	}
	if appid != "" {
		base = append(base, "appid = ?")
		args = append(args, appid)
	}
	if limit < 1 {
		limit = 20
	}

	if !useRegex {
		like := "%" + pattern + "%"
		switch scope {
		case "request":
			base = append(base, "post_data LIKE ?")
			args = append(args, like)
		case "response":
			base = append(base, "CAST(body AS TEXT) LIKE ?")
			args = append(args, like)
		case "all":
			base = append(base, "(url LIKE ? OR post_data LIKE ? OR CAST(body AS TEXT) LIKE ?)")
			args = append(args, like, like, like)
		default: // url
			base = append(base, "url LIKE ?")
			args = append(args, like)
		}
		query := "SELECT " + summaryColumns + " FROM requests WHERE " +
			strings.Join(base, " AND ") + " ORDER BY started_ms DESC LIMIT ?"
		args = append(args, limit)
		rows, err := s.read.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanSummary(rows)
	}

	// Regex: SQLite has no regex operator, so fetch only the target text and
	// filter in Go. The candidate window is bounded to protect memory.
	var column string
	switch scope {
	case "request":
		column = "COALESCE(post_data,'')"
	case "response":
		column = "COALESCE(CAST(body AS TEXT),'')"
	case "all":
		column = "(url || ' ' || COALESCE(post_data,'') || ' ' || COALESCE(CAST(body AS TEXT),''))"
	default:
		column = "url"
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx,
		"SELECT request_id, "+column+" FROM requests WHERE "+strings.Join(base, " AND ")+
			" ORDER BY started_ms DESC LIMIT 2000", args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			continue
		}
		if re.MatchString(text) {
			ids = append(ids, id)
			if len(ids) >= limit {
				break
			}
		}
	}
	rows.Close()
	if len(ids) == 0 {
		return []Record{}, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	idArgs := make([]any, len(ids))
	for i, id := range ids {
		idArgs[i] = id
	}
	res, err := s.read.QueryContext(ctx,
		"SELECT "+summaryColumns+" FROM requests WHERE request_id IN ("+placeholders+")", idArgs...)
	if err != nil {
		return nil, err
	}
	defer res.Close()
	return scanSummary(res)
}

// summaryColumns excludes the body so list/search never copy large blobs.
const summaryColumns = `request_id, session_id, appid, url, method, resource_type, status,
	status_text, mime_type, started_ms, finished_ms, duration_ms, bytes, failed, error_text`

func scanSummary(rows *sql.Rows) ([]Record, error) {
	out := []Record{}
	for rows.Next() {
		var r Record
		var failed int
		if err := rows.Scan(&r.RequestID, &r.SessionID, &r.AppID, &r.URL, &r.Method,
			&r.ResourceType, &r.Status, &r.StatusText, &r.MimeType, &r.StartedMS,
			&r.FinishedMS, &r.DurationMS, &r.Bytes, &failed, &r.ErrorText); err != nil {
			return nil, err
		}
		r.Failed = failed != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// Delete removes one request by id.
func (s *Store) Delete(ctx context.Context, id string) error {
	_, err := s.write.ExecContext(ctx, "DELETE FROM requests WHERE request_id = ?", id)
	return err
}

// Clear removes records matching the filters; both empty clears everything.
func (s *Store) Clear(ctx context.Context, appid, session string) (int64, error) {
	where := []string{"1=1"}
	args := []any{}
	if appid != "" {
		where = append(where, "appid = ?")
		args = append(args, appid)
	}
	if session != "" {
		where = append(where, "session_id = ?")
		args = append(args, session)
	}
	res, err := s.write.ExecContext(ctx,
		"DELETE FROM requests WHERE "+strings.Join(where, " AND "), args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Cleanup deletes records older than the cutoff.
func (s *Store) Cleanup(ctx context.Context, olderThan time.Time) error {
	_, err := s.write.ExecContext(ctx, "DELETE FROM requests WHERE started_ms < ?",
		olderThan.UnixMilli())
	return err
}

// HeadersJSON marshals a header map for storage.
func HeadersJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
