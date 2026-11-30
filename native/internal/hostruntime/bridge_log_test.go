package hostruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEventLogBuffersAndFlushesOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.jsonl")
	log, err := newEventLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		log.Log("bridge.event", map[string]any{"method": "Network.requestWillBeSent"})
	}
	log.Close()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "bridge.event"); got != 50 {
		t.Fatalf("expected 50 buffered lines, got %d", got)
	}
}

func TestEventLogCloseIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.jsonl")
	log, err := newEventLog(path)
	if err != nil {
		t.Fatal(err)
	}
	log.Log("a", nil)
	log.Close()
	log.Close()
	log.Log("after-close", nil)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "after-close") {
		t.Fatal("log accepted writes after close")
	}
}
