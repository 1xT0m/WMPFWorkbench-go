package hostruntime

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
	"time"
)

// eventLog persists every bridge-side event, including events the session state
// machine ignores. The observer worker writes observation/events.jsonl from a
// different process, so this channel is a separate append-only file.
// Only diagnostic metadata is logged: never CDP payloads, cookies or tickets.
//
// Writes are buffered and flushed periodically instead of an fsync per event.
// A busy mini program emits hundreds of Network/Debugger events per second, and
// a synchronous fsync on each one stalled the CDP path by seconds, which made
// DevTools' Network panel lag far behind real traffic.
type eventLog struct {
	mu     sync.Mutex
	f      *os.File
	w      *bufio.Writer
	began  time.Time
	closed bool
	done   chan struct{}
	once   sync.Once
}

func newEventLog(path string) (*eventLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	l := &eventLog{
		f:     f,
		w:     bufio.NewWriterSize(f, 64*1024),
		began: time.Now(),
		done:  make(chan struct{}),
	}
	go l.flushLoop()
	return l, nil
}

// flushLoop drains the buffer every 200ms so logs stay near real time without
// paying a disk sync for every single event.
func (l *eventLog) flushLoop() {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			l.mu.Lock()
			if !l.closed {
				_ = l.w.Flush()
			}
			l.mu.Unlock()
		case <-l.done:
			return
		}
	}
}

func (l *eventLog) Log(event string, payload map[string]any) {
	row := map[string]any{"event": event, "elapsed": time.Since(l.began).Seconds()}
	if len(payload) > 0 {
		row["payload"] = payload
	}
	data, err := json.Marshal(row)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	_, _ = l.w.Write(append(data, '\n'))
}

func (l *eventLog) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	_ = l.w.Flush()
	_ = l.f.Close()
	l.mu.Unlock()
	l.once.Do(func() { close(l.done) })
}
