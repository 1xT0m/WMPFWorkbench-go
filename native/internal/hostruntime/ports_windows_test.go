//go:build windows

package hostruntime

import "testing"

func TestParseListenerLine(t *testing.T) {
	line := "TCP    0.0.0.0:9421    0.0.0.0:0    LISTENING    4321"
	pid, ok := parseListenerLine(line, 9421)
	if !ok || pid != "4321" {
		t.Fatalf("pid=%q ok=%v", pid, ok)
	}
	if _, ok := parseListenerLine(line, 62000); ok {
		t.Fatal("wrong port accepted")
	}
}

func TestParseTasklistName(t *testing.T) {
	out := "\"Image Name\",\"PID\",\"Session Name\",\"Session#\",\"Mem Usage\"\n\"wxapkg-dump.exe\",\"4321\",\"Console\",\"1\",\"1,234 K\"\n"
	if got := parseTasklistName(out, "4321"); got != "wxapkg-dump.exe" {
		t.Fatalf("name=%q", got)
	}
}

func TestPortFromAddress(t *testing.T) {
	if got := portFromAddress("127.0.0.1:9421"); got != 9421 {
		t.Fatalf("port=%d", got)
	}
}
