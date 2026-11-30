package core

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestBodyKindClassifies(t *testing.T) {
	if got := bodyKind([]byte(`{"a":1}`), "application/json"); got != "text" {
		t.Fatalf("json should be text, got %q", got)
	}
	if got := bodyKind([]byte("hello world"), ""); got != "text" {
		t.Fatalf("plain ascii should be text, got %q", got)
	}
	if got := bodyKind([]byte{0x89, 'P', 'N', 'G', 0, 0, 0, 0}, "image/png"); got != "binary" {
		t.Fatalf("png should be binary, got %q", got)
	}
	if got := bodyKind(nil, ""); got != "empty" {
		t.Fatalf("nil should be empty, got %q", got)
	}
}

func TestMagicOfRecognises(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0}
	if got := magicOf(png); got != "png" {
		t.Fatalf("png magic=%q", got)
	}
	gzip := []byte{0x1f, 0x8b, 0x08, 0x00}
	if got := magicOf(gzip); got != "gzip" {
		t.Fatalf("gzip magic=%q", got)
	}
	zip := []byte("PK\x03\x04rest")
	if got := magicOf(zip); got != "zip" {
		t.Fatalf("zip magic=%q", got)
	}
	if got := magicOf([]byte("plain text")); got != "" {
		t.Fatalf("text should have no magic, got %q", got)
	}
}

func TestHexLinesAndPreview(t *testing.T) {
	data := []byte("Hello, world! This is a test payload longer than 16 bytes.")
	lines := hexLines(data, 0)
	if len(lines) == 0 || !strings.Contains(lines[0], "48656c6c6f") {
		t.Fatalf("hex lines wrong: %v", lines)
	}
	preview := previewBody(data, "", "text", 128, 128)
	if preview["kind"] != "text" {
		t.Fatalf("preview kind=%v", preview["kind"])
	}
	bin := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	pb := previewBody(bin, "image/png", "binary", 8, 8)
	if pb["magic"] != "png" {
		t.Fatalf("preview magic=%v", pb["magic"])
	}
	if _, ok := pb["head_hex"]; !ok {
		t.Fatalf("expected head_hex for large binary: %v", pb)
	}
}

func TestSliceByBytesAndLines(t *testing.T) {
	data := []byte("0123456789")
	chunk, more := sliceByBytes(data, 3, 4)
	if string(chunk) != "3456" || !more {
		t.Fatalf("slice=%q more=%v", chunk, more)
	}
	if _, more := sliceByBytes(data, 9, 4); more {
		t.Fatal("last byte should report no more")
	}
	text := []byte("a\nb\nc\nd")
	got, more, err := sliceByLines(text, 2, 3, false)
	if err != nil || got != "b\nc" || !more {
		t.Fatalf("lines=%q more=%v err=%v", got, more, err)
	}
	// pretty reformats JSON so each field lands on its own line.
	pretty, _, err := sliceByLines([]byte(`{"a":1,"b":2}`), 2, 3, true)
	if err != nil || !strings.Contains(pretty, `"a"`) {
		t.Fatalf("pretty lines=%q err=%v", pretty, err)
	}
}

func TestJoinPostDataEntries(t *testing.T) {
	raw := []byte{0x00, 0x01, 0xff, 'x'}
	entries := []any{
		map[string]any{"bytes": base64.StdEncoding.EncodeToString(raw[:2])},
		map[string]any{"bytes": base64.StdEncoding.EncodeToString(raw[2:])},
	}
	got := joinPostDataEntries(entries)
	if len(got) != len(raw) {
		t.Fatalf("len=%d want %d", len(got), len(raw))
	}
	for i := range raw {
		if got[i] != raw[i] {
			t.Fatalf("byte %d = %x want %x", i, got[i], raw[i])
		}
	}
}
